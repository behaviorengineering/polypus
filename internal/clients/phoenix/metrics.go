package phoenix

import (
	"context"
	"encoding/json"
	"strings"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

const projectDayMetricsQuery = `
query PhoenixProjectDayMetrics(
  $id: ID!
  $timeRange: TimeRange!
  $fClientGet: String!
  $fChat: String!
  $fRouter: String!
  $fBatch: String!
  $fSpeech: String!
  $fTranscription: String!
  $fEmbeddings: String!
  $fSystemOne: String!
  $fTool: String!
  $fToolError: String!
  $fIntervention: String!
  $fStreamDrop: String!
  $fHTTP429: String!
  $fHTTP503: String!
) {
  node(id: $id) {
    ... on Project {
      p50: latencyMsQuantile(probability: 0.5, timeRange: $timeRange)
      p90: latencyMsQuantile(probability: 0.9, timeRange: $timeRange)
      p99: latencyMsQuantile(probability: 0.99, timeRange: $timeRange)
      clientGet: recordCount(timeRange: $timeRange, filterCondition: $fClientGet)
      chat: recordCount(timeRange: $timeRange, filterCondition: $fChat)
      router: recordCount(timeRange: $timeRange, filterCondition: $fRouter)
      batch: recordCount(timeRange: $timeRange, filterCondition: $fBatch)
      speech: recordCount(timeRange: $timeRange, filterCondition: $fSpeech)
      transcription: recordCount(timeRange: $timeRange, filterCondition: $fTranscription)
      embeddings: recordCount(timeRange: $timeRange, filterCondition: $fEmbeddings)
      systemone: recordCount(timeRange: $timeRange, filterCondition: $fSystemOne)
      tool: recordCount(timeRange: $timeRange, filterCondition: $fTool)
      toolError: recordCount(timeRange: $timeRange, filterCondition: $fToolError)
      intervention: recordCount(timeRange: $timeRange, filterCondition: $fIntervention)
      streamDrop: recordCount(timeRange: $timeRange, filterCondition: $fStreamDrop)
      http429: recordCount(timeRange: $timeRange, filterCondition: $fHTTP429)
      http503: recordCount(timeRange: $timeRange, filterCondition: $fHTTP503)
      spanAnnotationNames
    }
  }
}`

const spanAnnotationSummaryQuery = `
query PhoenixSpanAnnotationSummary($id: ID!, $timeRange: TimeRange!, $name: String!) {
  node(id: $id) {
    ... on Project {
      spanAnnotationSummary(annotationName: $name, timeRange: $timeRange) {
        mean
      }
    }
  }
}`

// DayMetrics is one UTC day's Phoenix Metrics totals (absolute counts, not deltas).
type DayMetrics struct {
	LatencyP50Ms   float64
	LatencyP90Ms   float64
	LatencyP99Ms   float64
	ChainInventory int64
	LLMSpans       int64
	Batch          int64
	Speech         int64
	Transcription  int64
	Embeddings     int64
	SystemOne      int64
	Tool           int64
	ToolError      int64
	Intervention   int64
	StreamDrop     int64
	HTTP429        int64
	HTTP503        int64
	AnnotationMean float64
}

// DayMetrics loads Phoenix project metrics for a time range.
func (c *Client) DayMetrics(ctx context.Context, projectID string, tr TimeRange) (DayMetrics, error) {
	const op = "phoenix.DayMetrics"
	if strings.TrimSpace(projectID) == "" {
		projectID = DefaultProjectRelayID
	}
	vars := map[string]any{
		gqlVarProjectID:  projectID,
		gqlVarTimeRange:  tr,
		"fClientGet":     FilterClientGETInName,
		"fChat":          FilterPolypusChatInName,
		"fRouter":        FilterPolypusRouterInName,
		"fBatch":         FilterPolypusBatchInName,
		"fSpeech":        FilterPolypusSpeechInName,
		"fTranscription": FilterPolypusTranscriptionInName,
		"fEmbeddings":    FilterPolypusEmbeddingsInName,
		"fSystemOne":     FilterPolypusSystemOneInName,
		"fTool":          FilterSpanKindTOOL,
		"fToolError":     FilterSpanKindTOOLError,
		"fIntervention":  FilterInterventionPresent,
		"fStreamDrop":    FilterStreamSSEDrop,
		"fHTTP429":       FilterHTTP429,
		"fHTTP503":       FilterHTTP503,
	}
	body, err := c.graphQL(ctx, projectDayMetricsQuery, vars)
	if err != nil {
		return DayMetrics{}, err
	}
	var parsed struct {
		Data struct {
			Node *struct {
				P50                 *float64 `json:"p50"`
				P90                 *float64 `json:"p90"`
				P99                 *float64 `json:"p99"`
				ClientGet           int      `json:"clientGet"`
				Chat                int      `json:"chat"`
				Router              int      `json:"router"`
				Batch               int      `json:"batch"`
				Speech              int      `json:"speech"`
				Transcription       int      `json:"transcription"`
				Embeddings          int      `json:"embeddings"`
				SystemOne           int      `json:"systemone"`
				Tool                int      `json:"tool"`
				ToolError           int      `json:"toolError"`
				Intervention        int      `json:"intervention"`
				StreamDrop          int      `json:"streamDrop"`
				HTTP429             int      `json:"http429"`
				HTTP503             int      `json:"http503"`
				SpanAnnotationNames []string `json:"spanAnnotationNames"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return DayMetrics{}, derrors.Wrap(err, derrors.CodeUnavailable, op, "decode")
	}
	if parsed.Data.Node == nil {
		return DayMetrics{}, derrors.New(derrors.CodeUnavailable, op, "missing project node")
	}
	n := parsed.Data.Node
	out := DayMetrics{
		ChainInventory: int64(n.ClientGet),
		LLMSpans:       int64(n.Chat + n.Router),
		Batch:          int64(n.Batch),
		Speech:         int64(n.Speech),
		Transcription:  int64(n.Transcription),
		Embeddings:     int64(n.Embeddings),
		SystemOne:      int64(n.SystemOne),
		Tool:           int64(n.Tool),
		ToolError:      int64(n.ToolError),
		Intervention:   int64(n.Intervention),
		StreamDrop:     int64(n.StreamDrop),
		HTTP429:        int64(n.HTTP429),
		HTTP503:        int64(n.HTTP503),
	}
	if n.P50 != nil {
		out.LatencyP50Ms = *n.P50
	}
	if n.P90 != nil {
		out.LatencyP90Ms = *n.P90
	}
	if n.P99 != nil {
		out.LatencyP99Ms = *n.P99
	}
	if len(n.SpanAnnotationNames) > 0 {
		mean, err := c.spanAnnotationMean(ctx, projectID, tr, n.SpanAnnotationNames[0])
		if err != nil {
			return DayMetrics{}, err
		}
		out.AnnotationMean = mean
	}
	return out, nil
}

func (c *Client) spanAnnotationMean(ctx context.Context, projectID string, tr TimeRange, name string) (float64, error) {
	const op = "phoenix.spanAnnotationMean"
	body, err := c.graphQL(ctx, spanAnnotationSummaryQuery, map[string]any{
		gqlVarProjectID: projectID,
		gqlVarTimeRange: tr,
		"name":          name,
	})
	if err != nil {
		return 0, err
	}
	var parsed struct {
		Data struct {
			Node *struct {
				SpanAnnotationSummary *struct {
					Mean *float64 `json:"mean"`
				} `json:"spanAnnotationSummary"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, derrors.Wrap(err, derrors.CodeUnavailable, op, "decode")
	}
	if parsed.Data.Node == nil || parsed.Data.Node.SpanAnnotationSummary == nil ||
		parsed.Data.Node.SpanAnnotationSummary.Mean == nil {
		return 0, nil
	}
	return *parsed.Data.Node.SpanAnnotationSummary.Mean, nil
}

// RecordCount is a thin wrapper for tests and one-off probes.
func (c *Client) RecordCount(ctx context.Context, projectID string, tr TimeRange, filterCondition string) (int64, error) {
	const op = "phoenix.RecordCount"
	if strings.TrimSpace(projectID) == "" {
		projectID = DefaultProjectRelayID
	}
	const q = `
query PhoenixRecordCount($id: ID!, $timeRange: TimeRange!, $filter: String!) {
  node(id: $id) {
    ... on Project {
      recordCount(timeRange: $timeRange, filterCondition: $filter)
    }
  }
}`
	body, err := c.graphQL(ctx, q, map[string]any{
		gqlVarProjectID: projectID,
		gqlVarTimeRange: tr,
		"filter":        filterCondition,
	})
	if err != nil {
		return 0, err
	}
	var parsed struct {
		Data struct {
			Node *struct {
				RecordCount int `json:"recordCount"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, derrors.Wrap(err, derrors.CodeUnavailable, op, "decode")
	}
	if parsed.Data.Node == nil {
		return 0, derrors.New(derrors.CodeUnavailable, op, "missing project node")
	}
	return int64(parsed.Data.Node.RecordCount), nil
}
