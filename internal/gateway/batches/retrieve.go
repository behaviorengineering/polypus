package batches

import (
	"github.com/behaviorengineering/polypus/internal/batch"
	"github.com/maximhq/bifrost/core/schemas"
)

// retrieveView is the provider-neutral retrieve snapshot for the OpenAI mapper.
type retrieveView struct {
	Status         batch.Status
	RequestCounts  *batch.RequestCounts
	ProviderStatus string
	// Terminal marks a finished batch with no inline results to fetch.
	Terminal bool
	// FetchResults marks a batch that still needs BatchResults / provider output.
	FetchResults bool
}

// poll builds a Submitter poll from a retrieve snapshot and optional result lines.
func (v retrieveView) poll(lines []batch.LineResult) Poll {
	p := Poll{
		Status:         v.Status,
		RequestCounts:  v.RequestCounts,
		ProviderStatus: v.ProviderStatus,
		Lines:          lines,
	}
	if len(lines) > 0 && v.Status != batch.StatusFailed && v.Status != batch.StatusCancelled {
		p.Status = batch.StatusCompleted
	}
	return p
}

// mapBifrostRetrieve maps a Bifrost batch retrieve response into retrieveView.
func mapBifrostRetrieve(resp *schemas.BifrostBatchRetrieveResponse) retrieveView {
	if resp == nil {
		return retrieveView{}
	}
	st, fetch, terminal := mapBifrostBatchStatus(resp.Status)
	word := string(resp.Status)
	if resp.ProcessingStatus != nil {
		if s := *resp.ProcessingStatus; s != "" {
			word = s
		}
	}
	return retrieveView{
		Status:         st,
		RequestCounts:  mapBifrostRequestCounts(resp.RequestCounts),
		ProviderStatus: word,
		Terminal:       terminal,
		FetchResults:   fetch,
	}
}

func mapBifrostBatchStatus(st schemas.BatchStatus) (batch.Status, bool, bool) {
	switch st {
	case schemas.BatchStatusValidating:
		return batch.StatusValidating, false, false
	case schemas.BatchStatusInProgress:
		return batch.StatusInProgress, false, false
	case schemas.BatchStatusFinalizing:
		return batch.StatusFinalizing, false, false
	case schemas.BatchStatusCancelling:
		return batch.StatusCancelling, false, false
	case schemas.BatchStatusEnded, schemas.BatchStatusCompleted:
		return batch.StatusInProgress, true, false
	case schemas.BatchStatusFailed:
		return batch.StatusFailed, false, true
	case schemas.BatchStatusExpired:
		return batch.StatusExpired, false, true
	case schemas.BatchStatusCancelled:
		return batch.StatusCancelled, false, true
	case schemas.BatchStatusDeleted:
		return batch.StatusCancelled, false, true
	default:
		return batch.StatusInProgress, false, false
	}
}

func mapBifrostRequestCounts(c schemas.BatchRequestCounts) *batch.RequestCounts {
	if !requestCountsHonest(batch.RequestCounts{Total: c.Total, Completed: c.Completed, Failed: c.Failed}) {
		return nil
	}
	return &batch.RequestCounts{Total: c.Total, Completed: c.Completed, Failed: c.Failed}
}

// requestCountsHonest reports whether a provider count triple is safe to publish live.
func requestCountsHonest(c batch.RequestCounts) bool {
	return c.Total > 0 && c.Completed >= 0 && c.Failed >= 0 && c.Completed+c.Failed <= c.Total
}

// applyLiveRequestCounts copies honest progress onto meta, keeping create-time total.
func applyLiveRequestCounts(meta *batch.Meta, live *batch.RequestCounts) {
	if live == nil || !requestCountsHonest(*live) {
		return
	}
	out := *live
	if meta.RequestCounts.Total > 0 {
		out.Total = meta.RequestCounts.Total
	}
	meta.RequestCounts = out
}
