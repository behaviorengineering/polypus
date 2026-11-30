package hostprices

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/clients/phoenix"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

type fakeStore struct {
	rows    []phoenix.CustomModel
	creates []phoenix.CreateModelInput
	updates []phoenix.UpdateModelInput
	listErr error
	failOn  string
}

func (f *fakeStore) ListCustom(context.Context) ([]phoenix.CustomModel, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]phoenix.CustomModel, len(f.rows))
	copy(out, f.rows)
	return out, nil
}

func (f *fakeStore) Create(_ context.Context, in phoenix.CreateModelInput) error {
	if f.failOn == in.NamePattern {
		return errors.New("busy")
	}
	f.creates = append(f.creates, in)
	f.rows = append(f.rows, phoenix.CustomModel{
		ID: "m" + in.Name, Provider: in.Provider, NamePattern: in.NamePattern, Prices: in.Costs,
	})
	return nil
}

func (f *fakeStore) Update(_ context.Context, in phoenix.UpdateModelInput) error {
	if f.failOn == in.NamePattern {
		return errors.New("busy")
	}
	f.updates = append(f.updates, in)
	for i := range f.rows {
		if f.rows[i].ID == in.ID {
			f.rows[i].Prices = in.Costs
			f.rows[i].NamePattern = in.NamePattern
		}
	}
	return nil
}

func testLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestCreateSyncerSkipsEmptyURL(t *testing.T) {
	t.Parallel()
	s, err := (Config{}).CreateSyncer()
	if err != nil || s != nil {
		t.Fatalf("syncer=%v err=%v, want skip", s, err)
	}
}

func TestCreateSyncerRequiresLogger(t *testing.T) {
	t.Parallel()
	_, err := (Config{Store: &fakeStore{}}).CreateSyncer()
	if derrors.CodeOf(err) != derrors.CodeInvalid {
		t.Fatalf("want invalid, got %v", err)
	}
}

func TestApplyListRequiresDeadline(t *testing.T) {
	t.Parallel()
	s, err := (Config{Logger: testLog(), Store: &fakeStore{}}).CreateSyncer()
	if err != nil {
		t.Fatal(err)
	}
	err = s.ApplyList(context.Background(), "openrouter", KindOpenRouter, []string{"x"}, []byte(`{}`))
	if derrors.CodeOf(err) != derrors.CodeFailedPrecondition {
		t.Fatalf("want failed precondition, got %v", err)
	}
}

func TestApplyListCreateSkipUpdate(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	s, err := (Config{Logger: testLog(), Store: store}).CreateSyncer()
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"result":[{"name":"@cf/google/gemma-4-26b-a4b-it","properties":[{"property_id":"price","value":[{"unit":"per M input tokens","price":0.03},{"unit":"per M output tokens","price":0.12}]}]}]}`)
	down := "@cf/google/gemma-4-26b-a4b-it"
	ctx := testCtx(t)
	if err := s.ApplyList(ctx, "cf_local", KindCloudflare, []string{down}, raw); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyList(ctx, "cf_local", KindCloudflare, []string{down}, raw); err != nil {
		t.Fatal(err)
	}
	if len(store.creates) != 1 || len(store.updates) != 0 {
		t.Fatalf("create=%d update=%d", len(store.creates), len(store.updates))
	}
	raw2 := []byte(`{"result":[{"name":"@cf/google/gemma-4-26b-a4b-it","properties":[{"property_id":"price","value":[{"unit":"per M input tokens","price":0.05},{"unit":"per M output tokens","price":0.12}]}]}]}`)
	if err := s.ApplyList(ctx, "cf_local", KindCloudflare, []string{down}, raw2); err != nil {
		t.Fatal(err)
	}
	if len(store.updates) != 1 {
		t.Fatalf("update=%d", len(store.updates))
	}
}

func TestApplyListOpenRouterCache(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	s, err := (Config{Logger: testLog(), Store: store}).CreateSyncer()
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"data":[{"id":"anthropic/claude-sonnet-4.5","pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.0000003","input_cache_write":"0.00000375"}}]}`)
	ctx := testCtx(t)
	if err := s.ApplyList(ctx, "openrouter", KindOpenRouter, []string{"anthropic/claude-sonnet-4.5"}, raw); err != nil {
		t.Fatal(err)
	}
	if len(store.creates) != 1 {
		t.Fatalf("creates=%d", len(store.creates))
	}
	costs := store.creates[0].Costs
	if len(costs) != 4 {
		t.Fatalf("costs %d, want 4: %+v", len(costs), costs)
	}
	if costs[2].TokenType != phoenix.TokenTypeCacheRead || costs[2].CostPerMillionTokens != 0.3 {
		t.Fatalf("cache read %+v", costs[2])
	}
	if costs[3].TokenType != phoenix.TokenTypeCacheWrite || costs[3].CostPerMillionTokens != 3.75 {
		t.Fatalf("cache write %+v", costs[3])
	}
}

func TestApplyListUpdatesWhenCacheMissing(t *testing.T) {
	t.Parallel()
	store := &fakeStore{rows: []phoenix.CustomModel{{
		ID: "m1", Provider: "openrouter", NamePattern: "^google/gemini-3-flash-preview$",
		Prices: []phoenix.TokenPrice{
			{TokenType: phoenix.TokenTypeInput, Kind: phoenix.KindPrompt, CostPerMillionTokens: 0.5},
			{TokenType: phoenix.TokenTypeOutput, Kind: phoenix.KindCompletion, CostPerMillionTokens: 3},
		},
	}}}
	s, err := (Config{Logger: testLog(), Store: store}).CreateSyncer()
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"data":[{"id":"google/gemini-3-flash-preview","pricing":{"prompt":"0.0000005","completion":"0.000003","input_cache_read":"0.00000005","input_cache_write":"0.0000000833333333"}}]}`)
	if err := s.ApplyList(testCtx(t), "openrouter", KindOpenRouter, []string{"google/gemini-3-flash-preview"}, raw); err != nil {
		t.Fatal(err)
	}
	if len(store.creates) != 0 || len(store.updates) != 1 {
		t.Fatalf("create=%d update=%d", len(store.creates), len(store.updates))
	}
	if len(store.updates[0].Costs) != 4 {
		t.Fatalf("costs %+v", store.updates[0].Costs)
	}
}

func TestApplyListContinuesAfterUpdateError(t *testing.T) {
	t.Parallel()
	store := &fakeStore{
		failOn: "^google/gemini-2\\.5-flash$",
		rows: []phoenix.CustomModel{
			{ID: "m1", Provider: "openrouter", NamePattern: "^google/gemini-2\\.5-flash$", Prices: []phoenix.TokenPrice{
				{TokenType: phoenix.TokenTypeInput, Kind: phoenix.KindPrompt, CostPerMillionTokens: 0.3},
				{TokenType: phoenix.TokenTypeOutput, Kind: phoenix.KindCompletion, CostPerMillionTokens: 2.5},
			}},
			{ID: "m2", Provider: "openrouter", NamePattern: "^google/gemini-3-flash-preview$", Prices: []phoenix.TokenPrice{
				{TokenType: phoenix.TokenTypeInput, Kind: phoenix.KindPrompt, CostPerMillionTokens: 0.5},
				{TokenType: phoenix.TokenTypeOutput, Kind: phoenix.KindCompletion, CostPerMillionTokens: 3},
			}},
		},
	}
	s, err := (Config{Logger: testLog(), Store: store}).CreateSyncer()
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"data":[{"id":"google/gemini-2.5-flash","pricing":{"prompt":"0.0000003","completion":"0.0000025","input_cache_read":"0.00000003","input_cache_write":"0.000000083"}},{"id":"google/gemini-3-flash-preview","pricing":{"prompt":"0.0000005","completion":"0.000003","input_cache_read":"0.00000005","input_cache_write":"0.000000083"}}]}`)
	err = s.ApplyList(testCtx(t), "openrouter", KindOpenRouter, []string{"google/gemini-2.5-flash", "google/gemini-3-flash-preview"}, raw)
	if err == nil {
		t.Fatal("want joined update error")
	}
	if len(store.updates) != 1 || store.updates[0].Name != "openrouter/google/gemini-3-flash-preview" {
		t.Fatalf("updates %+v", store.updates)
	}
}
