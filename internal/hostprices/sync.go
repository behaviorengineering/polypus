package hostprices

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/behaviorengineering/polypus/internal/clients/phoenix"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/outbound"
)

const (
	opApply = "hostprices.ApplyList"
	// ActionTimeout is the upsert job budget. The models list read does not share it.
	ActionTimeout = 30 * time.Second
)

// Syncer consumes a vendor models-list payload and upserts Phoenix custom rows.
type Syncer interface {
	ApplyList(ctx context.Context, backendID, kind string, allow []string, listJSON []byte) error
}

// ModelStore is Phoenix Settings → Models without HTTP. Tests inject a fake.
type ModelStore interface {
	ListCustom(ctx context.Context) ([]phoenix.CustomModel, error)
	Create(ctx context.Context, in phoenix.CreateModelInput) error
	Update(ctx context.Context, in phoenix.UpdateModelInput) error
}

// Config builds a Syncer. Empty BaseURL skips (nil Syncer, nil error) unless Store or Client is set.
type Config struct {
	BaseURL    string
	APIKey     string
	Logger     *slog.Logger
	HTTPClient *http.Client
	Client     *phoenix.Client
	Store      ModelStore
	Policies   *outbound.Policies
}

// CreateSyncer returns a Phoenix-backed Syncer, or nil when Phoenix is not configured.
func (c Config) CreateSyncer() (Syncer, error) {
	if strings.TrimSpace(c.BaseURL) == "" && c.Client == nil && c.Store == nil {
		return nil, nil
	}
	if c.Logger == nil {
		return nil, derrors.New(derrors.CodeInvalid, opApply, "logger required")
	}
	store := c.Store
	if store == nil {
		client := c.Client
		if client == nil {
			pc, err := phoenix.Config{
				BaseURL:  c.BaseURL,
				APIKey:   c.APIKey,
				HTTP:     c.HTTPClient,
				Policies: c.Policies,
			}.CreateClient()
			if err != nil {
				return nil, err
			}
			client = pc
		}
		store = phoenixStore{client: client}
	}
	return &listSyncer{store: store, log: c.Logger}, nil
}

// ApplyList upserts Phoenix custom rows for allow-listed slugs from a backend
// models-list JSON body. Empty BaseURL skips.
func (c Config) ApplyList(ctx context.Context, backendID, kind string, allow []string, listJSON []byte) error {
	syncer, err := c.CreateSyncer()
	if err != nil {
		return err
	}
	if syncer == nil {
		return nil
	}
	return syncer.ApplyList(ctx, backendID, kind, allow, listJSON)
}

type listSyncer struct {
	store ModelStore
	log   *slog.Logger
}

type phoenixStore struct {
	client *phoenix.Client
}

func (p phoenixStore) ListCustom(ctx context.Context) ([]phoenix.CustomModel, error) {
	return p.client.ListCustomModels(ctx)
}

func (p phoenixStore) Create(ctx context.Context, in phoenix.CreateModelInput) error {
	return p.client.CreateModel(ctx, in)
}

func (p phoenixStore) Update(ctx context.Context, in phoenix.UpdateModelInput) error {
	return p.client.UpdateModel(ctx, in)
}

func (s *listSyncer) ApplyList(ctx context.Context, backendID, kind string, allow []string, listJSON []byte) error {
	if s == nil || s.store == nil {
		return nil
	}
	if ctx == nil {
		return derrors.New(derrors.CodeInvalid, opApply, "context required")
	}
	if _, ok := ctx.Deadline(); !ok {
		return derrors.New(derrors.CodeFailedPrecondition, opApply, "context deadline required")
	}
	if len(listJSON) == 0 || len(allow) == 0 {
		return nil
	}
	existing, err := s.store.ListCustom(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, down := range allow {
		rate, err := ParseRate(kind, down, listJSON)
		if errors.Is(err, ErrRateMiss) {
			s.log.Debug("polypus: host price missing on list", "backend", backendID, "model", down)
			continue
		}
		if err != nil {
			s.log.Warn("polypus: host price parse failed", "backend", backendID, "model", down, "err", err)
			errs = append(errs, derrors.Wrap(err, derrors.CodeInvalid, opApply, "parse rate").
				With("backend", backendID).With("model", down))
			continue
		}
		pattern := "^" + regexp.QuoteMeta(down) + "$"
		name := prefixModelID(backendID, down)
		costs := costsFromRate(rate)
		if row, ok := findModel(existing, backendID, pattern); ok {
			if ratesEqual(rateFromPrices(row.Prices), rate) {
				continue
			}
			if err := s.store.Update(ctx, phoenix.UpdateModelInput{
				ID: row.ID, Name: name, Provider: backendID, NamePattern: pattern, Costs: costs,
			}); err != nil {
				s.log.Warn("polypus: phoenix host price update failed", "backend", backendID, "model", down, "err", err)
				errs = append(errs, derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), opApply, "update model").
					With("backend", backendID).With("model", down))
			}
			continue
		}
		if err := s.store.Create(ctx, phoenix.CreateModelInput{
			Name: name, Provider: backendID, NamePattern: pattern, Costs: costs,
		}); err != nil {
			s.log.Warn("polypus: phoenix host price create failed", "backend", backendID, "model", down, "err", err)
			errs = append(errs, derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), opApply, "create model").
				With("backend", backendID).With("model", down))
		}
	}
	return errors.Join(errs...)
}

func prefixModelID(backendID, modelID string) string {
	backendID = strings.TrimSpace(backendID)
	modelID = strings.TrimSpace(modelID)
	if backendID == "" {
		return modelID
	}
	if strings.HasPrefix(modelID, backendID+"/") {
		return modelID
	}
	return backendID + "/" + modelID
}

func costsFromRate(rate Rate) []phoenix.TokenPrice {
	costs := []phoenix.TokenPrice{
		{TokenType: phoenix.TokenTypeInput, Kind: phoenix.KindPrompt, CostPerMillionTokens: rate.InputUSDPerMillion},
		{TokenType: phoenix.TokenTypeOutput, Kind: phoenix.KindCompletion, CostPerMillionTokens: rate.OutputUSDPerMillion},
	}
	if rate.CacheReadUSDPerMillion != nil {
		costs = append(costs, phoenix.TokenPrice{
			TokenType: phoenix.TokenTypeCacheRead, Kind: phoenix.KindPrompt,
			CostPerMillionTokens: *rate.CacheReadUSDPerMillion,
		})
	}
	if rate.CacheWriteUSDPerMillion != nil {
		costs = append(costs, phoenix.TokenPrice{
			TokenType: phoenix.TokenTypeCacheWrite, Kind: phoenix.KindPrompt,
			CostPerMillionTokens: *rate.CacheWriteUSDPerMillion,
		})
	}
	return costs
}

func rateFromPrices(prices []phoenix.TokenPrice) Rate {
	var rate Rate
	for _, p := range prices {
		switch {
		case p.TokenType == phoenix.TokenTypeInput && p.Kind == phoenix.KindPrompt:
			rate.InputUSDPerMillion = p.CostPerMillionTokens
		case p.TokenType == phoenix.TokenTypeOutput && p.Kind == phoenix.KindCompletion:
			rate.OutputUSDPerMillion = p.CostPerMillionTokens
		case p.TokenType == phoenix.TokenTypeCacheRead && p.Kind == phoenix.KindPrompt:
			v := p.CostPerMillionTokens
			rate.CacheReadUSDPerMillion = &v
		case p.TokenType == phoenix.TokenTypeCacheWrite && p.Kind == phoenix.KindPrompt:
			v := p.CostPerMillionTokens
			rate.CacheWriteUSDPerMillion = &v
		}
	}
	return rate
}

func findModel(rows []phoenix.CustomModel, provider, pattern string) (phoenix.CustomModel, bool) {
	for _, row := range rows {
		if row.Provider != provider || row.NamePattern != pattern {
			continue
		}
		return row, true
	}
	return phoenix.CustomModel{}, false
}
