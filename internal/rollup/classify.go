package rollup

import (
	"strings"

	"github.com/behaviorengineering/polypus/internal/config"
)

// MixIndex maps downstream model ids to cheap or strong for stage routers.
type MixIndex struct {
	cheap  map[string]struct{}
	strong map[string]struct{}
}

// NewMixIndex builds cheap and strong sets from router efficient and capable leaves.
func NewMixIndex(cfg config.RouterConfig) MixIndex {
	cheap := make(map[string]struct{})
	strong := make(map[string]struct{})
	for _, r := range cfg.Routers {
		if r.Route.Type != config.RouteStageRouter {
			continue
		}
		if m := strings.TrimSpace(r.Route.Efficient); m != "" {
			cheap[normalizeModelID(m)] = struct{}{}
		}
		if m := strings.TrimSpace(r.Route.Capable); m != "" {
			strong[normalizeModelID(m)] = struct{}{}
		}
	}
	return MixIndex{cheap: cheap, strong: strong}
}

func normalizeModelID(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// TierFor returns the mix tier for a downstream model id.
func (idx MixIndex) TierFor(model string) MixTier {
	m := normalizeModelID(model)
	if m == "" {
		return MixOther
	}
	if _, ok := idx.cheap[m]; ok {
		return MixCheap
	}
	if _, ok := idx.strong[m]; ok {
		return MixStrong
	}
	return MixOther
}
