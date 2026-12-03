package batches

import (
	"context"

	"github.com/behaviorengineering/polypus/internal/batch"
	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/gateway/router"
	"github.com/maximhq/bifrost/core/schemas"
)

// BifrostBatches is the Message Batches surface submitters need; router.ClaudeBatches
// implements it today.
type BifrostBatches interface {
	Create(ctx context.Context, backendID, model string, lines []batch.InputLine) (string, error)
	Status(ctx context.Context, backendID, batchID string) (router.BatchPoll, error)
	Results(ctx context.Context, backendID, batchID, publicModel string) ([]batch.LineResult, error)
	Cancel(ctx context.Context, backendID, batchID string) error
}

const opBifrost = "batches.bifrost"

type bifrostSubmitter struct {
	batches BifrostBatches
	backend config.BackendDef
}

// NewBifrostSubmitter runs batches on an Anthropic (or other Bifrost batch) backend.
// Panics if batches is nil.
func NewBifrostSubmitter(batches BifrostBatches, backend config.BackendDef) Submitter {
	if batches == nil {
		panic("batches.NewBifrostSubmitter: nil BifrostBatches")
	}
	return bifrostSubmitter{batches: batches, backend: backend}
}

func (s bifrostSubmitter) Validate(job Job) error {
	if job.Endpoint != batch.EndpointChatCompletions {
		return derrors.New(derrors.CodeInvalid, opBifrost, "bifrost batches support /v1/chat/completions only").
			With("endpoint", job.Endpoint)
	}
	return nil
}

func (s bifrostSubmitter) Submit(ctx context.Context, job Job, meta *batch.Meta) error {
	id, err := s.batches.Create(ctx, s.backend.ID, job.Downstream, job.Lines)
	if err != nil {
		return derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), opBifrost, "submit").With("batch_id", meta.ID)
	}
	meta.UpstreamBatchID = id
	return nil
}

func (s bifrostSubmitter) Poll(ctx context.Context, meta batch.Meta) (Poll, error) {
	st, err := s.batches.Status(ctx, s.backend.ID, meta.UpstreamBatchID)
	if err != nil {
		return Poll{}, derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), opBifrost, "status").With("batch_id", meta.ID)
	}
	view := mapRouterBatchPoll(st)
	if view.FetchResults {
		lines, err := s.batches.Results(ctx, s.backend.ID, meta.UpstreamBatchID, meta.PublicModel)
		if err != nil {
			return Poll{}, derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), opBifrost, "results").With("batch_id", meta.ID)
		}
		return view.poll(lines), nil
	}
	return view.poll(nil), nil
}

func (s bifrostSubmitter) Cancel(ctx context.Context, meta batch.Meta) error {
	if err := s.batches.Cancel(ctx, s.backend.ID, meta.UpstreamBatchID); err != nil {
		return derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), opBifrost, "cancel").With("batch_id", meta.ID)
	}
	return nil
}

func mapRouterBatchPoll(st router.BatchPoll) retrieveView {
	word := st.ProcessingStatus
	if word == "" {
		word = string(st.Status)
	}
	resp := &schemas.BifrostBatchRetrieveResponse{
		Status:        st.Status,
		RequestCounts: st.RequestCounts,
	}
	if word != "" {
		resp.ProcessingStatus = &word
	}
	return mapBifrostRetrieve(resp)
}
