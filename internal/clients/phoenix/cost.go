package phoenix

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

// DefaultProjectRelayID is Phoenix relay id for Project:1 (default project).
const DefaultProjectRelayID = "UHJvamVjdDox"

// maxTopModelsByCost keeps the former Phoenix 22 connection page size after the
// 23 schema dropped first/edges and returns a list.
const maxTopModelsByCost = 25

const projectCostQuery = `
query PhoenixProjectCost($id: ID!, $timeRange: TimeRange!) {
  node(id: $id) {
    ... on Project {
      costSummary(timeRange: $timeRange) {
        total { cost tokens }
      }
      topModelsByCost(timeRange: $timeRange) {
        name
        costSummary { total { cost tokens } }
      }
    }
  }
}`

// TimeRange is Phoenix Metrics time window.
type TimeRange struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// UTCDayTimeRange returns inclusive UTC day bounds for costSummary.
func UTCDayTimeRange(day string) (TimeRange, error) {
	const op = "phoenix.UTCDayTimeRange"
	t, err := time.ParseInLocation("2006-01-02", day, time.UTC)
	if err != nil {
		return TimeRange{}, derrors.Wrap(err, derrors.CodeInvalid, op, "parse day")
	}
	end := t.Add(24 * time.Hour)
	return TimeRange{
		Start: t.Format(time.RFC3339),
		End:   end.Format(time.RFC3339),
	}, nil
}

// CostSummary fetches total USD cost for the project and time range.
func (c *Client) CostSummary(ctx context.Context, projectID string, tr TimeRange) (float64, error) {
	summary, _, err := c.projectCost(ctx, projectID, tr)
	if err != nil {
		return 0, err
	}
	return summary.TotalCost, nil
}

// TopModelCost is one row from topModelsByCost.
type TopModelCost struct {
	Name   string
	Cost   float64
	Tokens int64
}

// TopModelsByCost lists models ranked by cost for the window.
func (c *Client) TopModelsByCost(ctx context.Context, projectID string, tr TimeRange) ([]TopModelCost, error) {
	_, models, err := c.projectCost(ctx, projectID, tr)
	return models, err
}

type costSummaryTotal struct {
	TotalCost   float64
	TotalTokens int64
}

func (c *Client) projectCost(ctx context.Context, projectID string, tr TimeRange) (costSummaryTotal, []TopModelCost, error) {
	const op = "phoenix.projectCost"
	if strings.TrimSpace(projectID) == "" {
		projectID = DefaultProjectRelayID
	}
	body, err := c.graphQL(ctx, projectCostQuery, map[string]any{
		gqlVarProjectID: projectID,
		gqlVarTimeRange: tr,
	})
	if err != nil {
		return costSummaryTotal{}, nil, err
	}
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")) {
		return costSummaryTotal{}, nil, derrors.New(derrors.CodeUnavailable, op, "graphql html response")
	}
	var parsed struct {
		Data struct {
			Node *struct {
				CostSummary struct {
					Total struct {
						Cost   float64 `json:"cost"`
						Tokens float64 `json:"tokens"`
					} `json:"total"`
				} `json:"costSummary"`
				TopModelsByCost []struct {
					Name        string `json:"name"`
					CostSummary struct {
						Total struct {
							Cost   float64 `json:"cost"`
							Tokens float64 `json:"tokens"`
						} `json:"total"`
					} `json:"costSummary"`
				} `json:"topModelsByCost"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return costSummaryTotal{}, nil, derrors.Wrap(err, derrors.CodeUnavailable, op, "decode")
	}
	if parsed.Data.Node == nil {
		return costSummaryTotal{}, nil, derrors.New(derrors.CodeUnavailable, op, "missing project node")
	}
	out := costSummaryTotal{
		TotalCost:   parsed.Data.Node.CostSummary.Total.Cost,
		TotalTokens: int64(parsed.Data.Node.CostSummary.Total.Tokens),
	}
	rawModels := parsed.Data.Node.TopModelsByCost
	if len(rawModels) > maxTopModelsByCost {
		rawModels = rawModels[:maxTopModelsByCost]
	}
	models := make([]TopModelCost, 0, len(rawModels))
	for _, row := range rawModels {
		models = append(models, TopModelCost{
			Name:   row.Name,
			Cost:   row.CostSummary.Total.Cost,
			Tokens: int64(row.CostSummary.Total.Tokens),
		})
	}
	return out, models, nil
}
