package config

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// DefaultSystemOneDownstream is the downstream model id when clients omit model on POST /v1/systemone.
const DefaultSystemOneDownstream = "typesafe/jev"

// BackendModels controls inventory sync and enablement for one backend.
type BackendModels struct {
	// Sync pulls upstream inventory when true (default). When false, list only allow entries.
	Sync *bool `yaml:"sync"`
	// AllowConfigured is true when the allow key was present in YAML (including empty list).
	AllowConfigured bool `yaml:"-"`
	// Allow is the enable list (bare or backend_id/… ids).
	Allow []string `yaml:"-"`
	// SystemOneAllowConfigured is true when systemone_allow was present in YAML.
	SystemOneAllowConfigured bool `yaml:"-"`
	// SystemOneAllow lists downstream ids for GET /v1/apis/systemone/models (optional).
	SystemOneAllow []string `yaml:"-"`
	// ExtraBody is per-model top-level JSON merged into an OpenRouter chat body
	// when the client omitted those keys. Keys are downstream model ids.
	ExtraBody map[string]map[string]any `yaml:"-"`
}

// UnmarshalYAML distinguishes missing allow from allow: [].
func (m *BackendModels) UnmarshalYAML(value *yaml.Node) error {
	var raw struct {
		Sync           *bool                     `yaml:"sync"`
		Allow          *[]string                 `yaml:"allow"`
		SystemOneAllow *[]string                 `yaml:"systemone_allow"`
		ExtraBody      map[string]map[string]any `yaml:"extra_body"`
	}
	// yaml.Node.Decode uses a fresh decoder without KnownFields, so a typo such as
	// alow would pass silently and turn the allow gate off. Keep this block strict.
	if err := decodeStrictNode(value, &raw); err != nil {
		return err
	}
	m.Sync = raw.Sync
	if raw.Allow != nil {
		m.AllowConfigured = true
		m.Allow = append([]string(nil), (*raw.Allow)...)
	}
	if raw.SystemOneAllow != nil {
		m.SystemOneAllowConfigured = true
		m.SystemOneAllow = append([]string(nil), (*raw.SystemOneAllow)...)
	}
	if raw.ExtraBody != nil {
		m.ExtraBody = raw.ExtraBody
	}
	return nil
}

// ShouldSync reports whether upstream /v1/models should be queried.
func (m *BackendModels) ShouldSync() bool {
	if m == nil || m.Sync == nil {
		return true
	}
	return *m.Sync
}

// HasAllowGate reports whether models.allow is set for this backend.
func (m *BackendModels) HasAllowGate() bool {
	return m != nil && m.AllowConfigured
}

// NormalizeDownstream strips a known backend_id/ prefix for allow matching.
func NormalizeDownstream(backendID, model string) string {
	backendID = strings.TrimSpace(backendID)
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	if backendID != "" && strings.HasPrefix(model, backendID+"/") {
		return strings.TrimSpace(model[len(backendID)+1:])
	}
	return model
}

// IsModelAllowed reports whether model may be listed or used for backendID.
// When the backend has no allow gate, always true.
func (b BackendDef) IsModelAllowed(model string) bool {
	if b.Models == nil || !b.Models.HasAllowGate() {
		return true
	}
	return ModelInAllowList(b.ID, model, b.Models.Allow)
}

// IsSystemOneDownstream reports whether downstream belongs on the SystemOne model catalog surface.
func (b BackendDef) IsSystemOneDownstream(downstream string) bool {
	if !b.HasCapability(CapSystemOne) {
		return false
	}
	if b.Models != nil && b.Models.SystemOneAllowConfigured {
		return ModelInAllowList(b.ID, downstream, b.Models.SystemOneAllow)
	}
	return ModelInAllowList(b.ID, downstream, []string{DefaultSystemOneDownstream})
}

// ModelInAllowList matches model against allow entries (bare or prefixed).
func ModelInAllowList(backendID, model string, allow []string) bool {
	model = strings.TrimSpace(model)
	if model == "" {
		return false
	}
	down := NormalizeDownstream(backendID, model)
	for _, entry := range allow {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		entryDown := NormalizeDownstream(backendID, entry)
		if model == entry || model == entryDown || down == entry || down == entryDown {
			return true
		}
		// Prefixed public id vs bare entry.
		if backendID != "" {
			if model == backendID+"/"+entryDown || model == backendID+"/"+entry {
				return true
			}
			if entry == backendID+"/"+down {
				return true
			}
		}
	}
	return false
}

// SyntheticAllowModels builds OpenAI-style public ids from allow when sync is off or as fill-in.
func SyntheticAllowModels(backendID string, allow []string) []string {
	out := make([]string, 0, len(allow))
	seen := make(map[string]struct{})
	for _, entry := range allow {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		down := NormalizeDownstream(backendID, entry)
		if down == "" {
			continue
		}
		id := backendID + "/" + down
		if backendID == "" {
			id = down
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// validate reports whether the models config is well-formed (optional fields).
func (m *BackendModels) validate(backendID string) error {
	if m == nil {
		return nil
	}
	if m.AllowConfigured {
		for i, a := range m.Allow {
			if strings.TrimSpace(a) == "" {
				return fmt.Errorf("router: backends.%s.models.allow[%d] empty", backendID, i)
			}
		}
	}
	if m.SystemOneAllowConfigured {
		for i, a := range m.SystemOneAllow {
			if strings.TrimSpace(a) == "" {
				return fmt.Errorf("router: backends.%s.models.systemone_allow[%d] empty", backendID, i)
			}
		}
	}
	return m.normalizeExtraBody(backendID)
}

// normalizeExtraBody stores extra_body under downstream model ids. A key written
// as backend_id/model collapses to model. An empty id, an empty body, or two keys
// that collapse to one id are config errors.
func (m *BackendModels) normalizeExtraBody(backendID string) error {
	if m == nil || len(m.ExtraBody) == 0 {
		return nil
	}
	out := make(map[string]map[string]any, len(m.ExtraBody))
	for raw, fields := range m.ExtraBody {
		key := NormalizeDownstream(backendID, strings.TrimSpace(raw))
		if key == "" {
			return fmt.Errorf("router: backends.%s.models.extra_body has an empty model id", backendID)
		}
		if len(fields) == 0 {
			return fmt.Errorf("router: backends.%s.models.extra_body.%s is empty", backendID, key)
		}
		if _, ok := out[key]; ok {
			return fmt.Errorf("router: backends.%s.models.extra_body.%s is duplicated", backendID, key)
		}
		out[key] = fields
	}
	m.ExtraBody = out
	return nil
}

// OpenRouterExtraBody returns the configured top-level fields for model on an
// OpenRouter backend. model may be the public id (backend_id/downstream) or the
// downstream id. Other backends return nil.
func (b BackendDef) OpenRouterExtraBody(model string) map[string]any {
	if !b.IsOpenRouter() || b.Models == nil || len(b.Models.ExtraBody) == 0 {
		return nil
	}
	if fields, ok := b.Models.ExtraBody[NormalizeDownstream(b.ID, model)]; ok {
		return fields
	}
	return nil
}
