package batches

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/behaviorengineering/polypus/internal/batch"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

func TestApplyLiveRequestCountsKeepsCreateTotal(t *testing.T) {
	meta := batch.Meta{RequestCounts: batch.RequestCounts{Total: 10, Completed: 0, Failed: 0}}
	live := batch.RequestCounts{Total: 10, Completed: 3, Failed: 1}
	applyLiveRequestCounts(&meta, &live)
	if meta.RequestCounts.Total != 10 || meta.RequestCounts.Completed != 3 || meta.RequestCounts.Failed != 1 {
		t.Fatalf("counts: %+v", meta.RequestCounts)
	}
}

func TestApplyLiveRequestCountsSkipsIncomplete(t *testing.T) {
	meta := batch.Meta{RequestCounts: batch.RequestCounts{Total: 5, Completed: 0, Failed: 0}}
	live := batch.RequestCounts{Total: 5, Completed: 4, Failed: 4}
	applyLiveRequestCounts(&meta, &live)
	if meta.RequestCounts.Completed != 0 {
		t.Fatalf("incomplete live must not apply: %+v", meta.RequestCounts)
	}
}

func TestRefreshRunningUpdatesHonestCounts(t *testing.T) {
	now := time.Unix(1_000, 0)
	sub := &fakeSubmitter{poll: Poll{
		Status:        batch.StatusInProgress,
		RequestCounts: &batch.RequestCounts{Total: 2, Completed: 1, Failed: 0},
	}}
	svc, _ := newTestService(t, sub, &now)
	meta, err := svc.Create(t.Context(), createRequest())
	if err != nil || meta.Status != batch.StatusInProgress {
		t.Fatalf("create: %+v %v", meta, err)
	}
	meta, err = svc.Refresh(t.Context(), batchBackend, meta)
	if err != nil || meta.Status != batch.StatusInProgress {
		t.Fatalf("refresh: %+v %v", meta, err)
	}
	if meta.RequestCounts.Completed != 1 || meta.RequestCounts.Failed != 0 {
		t.Fatalf("request_counts: %+v", meta.RequestCounts)
	}
}

func TestRefreshRecordsProviderStatusOnSpan(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = tp.Shutdown(context.Background())
	})
	now := time.Unix(1_000, 0)
	sub := &fakeSubmitter{poll: Poll{Status: batch.StatusInProgress, ProviderStatus: "queued"}}
	svc, _ := newTestService(t, sub, &now)
	meta, err := svc.Create(t.Context(), createRequest())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Refresh(t.Context(), batchBackend, meta); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, sp := range exporter.GetSpans() {
		for _, a := range sp.Attributes {
			if a.Key == "polypus.batch.provider_status" && a.Value.AsString() == "queued" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("expected polypus.batch.provider_status=queued on refresh span")
	}
}

func TestRefreshFinalizingStatus(t *testing.T) {
	now := time.Unix(1_000, 0)
	sub := &fakeSubmitter{poll: Poll{Status: batch.StatusFinalizing, ProviderStatus: "finalizing"}}
	svc, _ := newTestService(t, sub, &now)
	meta, err := svc.Create(t.Context(), createRequest())
	if err != nil {
		t.Fatal(err)
	}
	meta, err = svc.Refresh(t.Context(), batchBackend, meta)
	if err != nil || meta.Status != batch.StatusFinalizing {
		t.Fatalf("finalizing: %+v %v", meta, err)
	}
	if meta.ProviderStatus != "finalizing" {
		t.Fatalf("provider_status=%q", meta.ProviderStatus)
	}
}

func TestRefreshCompletedEmptyLinesFinalizes(t *testing.T) {
	now := time.Unix(1_000, 0)
	sub := &fakeSubmitter{poll: Poll{Status: batch.StatusCompleted}}
	svc, _ := newTestService(t, sub, &now)
	meta, err := svc.Create(t.Context(), createRequest())
	if err != nil {
		t.Fatal(err)
	}
	meta, err = svc.Refresh(t.Context(), batchBackend, meta)
	if err != nil || !meta.Status.Terminal() {
		t.Fatalf("empty completed lines must finalize: %+v %v", meta, err)
	}
	again, err := svc.Refresh(t.Context(), batchBackend, meta)
	if err != nil || again.Status != meta.Status {
		t.Fatalf("a later refresh must not poll a terminal batch: %+v %v", again, err)
	}
}

func TestRefreshPollErrorSetsPollMissOnRefreshSpan(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = tp.Shutdown(context.Background())
	})
	now := time.Unix(1_000, 0)
	sub := &fakeSubmitter{poll: Poll{Status: batch.StatusInProgress}}
	svc, _ := newTestService(t, sub, &now)
	meta, err := svc.Create(t.Context(), createRequest())
	if err != nil {
		t.Fatal(err)
	}
	sub.pollErr = derrors.New(derrors.CodeUnavailable, "p", "provider down")
	if _, err = svc.Refresh(t.Context(), batchBackend, meta); derrors.CodeOf(err) != derrors.CodeUnavailable {
		t.Fatalf("poll miss: %v", err)
	}
	found := false
	for _, sp := range exporter.GetSpans() {
		if sp.Name != "polypus.batch.refresh" {
			continue
		}
		for _, a := range sp.Attributes {
			if a.Key == "polypus.batch.poll_miss" && a.Value.AsBool() {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("expected polypus.batch.poll_miss=true on polypus.batch.refresh")
	}
}
