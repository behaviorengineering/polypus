// Package phoenix is the Arize Phoenix GraphQL client for Settings → Models.
package phoenix

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/behaviorengineering/polypus/internal/clients/httpx"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/outbound"
)

const (
	opCreate = "phoenix.CreateClient"
	opDo     = "phoenix.Do"
	maxBody  = 4 << 20

	TokenTypeInput      = "input"
	TokenTypeOutput     = "output"
	TokenTypeCacheRead  = "cache_read"
	TokenTypeCacheWrite = "cache_write"
	KindPrompt          = "PROMPT"
	KindCompletion      = "COMPLETION"
	ModelKindBuiltIn    = "BUILT_IN"

	gqlVarTimeRange = "timeRange"
	gqlVarProjectID = "id"
)

const (
	createModelMutation = `
mutation PhoenixCreateModel($input: CreateModelMutationInput!) {
  createModel(input: $input) {
    model { id name namePattern }
  }
}`
	updateModelMutation = `
mutation PhoenixUpdateModel($input: UpdateModelMutationInput!) {
  updateModel(input: $input) {
    model { id name namePattern }
  }
}`
	listGenerativeModelsQuery = `
query PhoenixGenerativeModels($after: String) {
  generativeModels(first: 100, after: $after) {
    pageInfo { hasNextPage endCursor }
    edges {
      node {
        id
        name
        provider
        namePattern
        kind
        tokenPrices { tokenType kind costPerMillionTokens }
      }
    }
  }
}`
)

// Config is Phoenix GraphQL access.
type Config struct {
	BaseURL  string
	APIKey   string
	HTTP     *http.Client
	Policies *outbound.Policies
}

// CreateClient builds a Client. Empty BaseURL is CodeInvalid. Nil HTTP is CodeInvalid.
func (c Config) CreateClient() (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return nil, derrors.New(derrors.CodeInvalid, opCreate, "phoenix base URL required")
	}
	if c.HTTP == nil {
		return nil, derrors.New(derrors.CodeInvalid, opCreate, "http client required")
	}
	return &Client{
		baseURL:  base,
		apiKey:   strings.TrimSpace(c.APIKey),
		http:     c.HTTP,
		policies: c.Policies,
	}, nil
}

// Client posts GraphQL to Phoenix.
type Client struct {
	baseURL  string
	apiKey   string
	http     *http.Client
	policies *outbound.Policies
}

// TokenPrice is one Phoenix tokenPrices / costs row.
type TokenPrice struct {
	TokenType            string  `json:"tokenType"`
	Kind                 string  `json:"kind"`
	CostPerMillionTokens float64 `json:"costPerMillionTokens"`
}

// CustomModel is a non-built-in Phoenix generative model row.
type CustomModel struct {
	ID          string
	Provider    string
	NamePattern string
	Prices      []TokenPrice
}

// CreateModelInput is CreateModelMutationInput.
type CreateModelInput struct {
	Name        string       `json:"name"`
	Provider    string       `json:"provider"`
	NamePattern string       `json:"namePattern"`
	Costs       []TokenPrice `json:"costs"`
}

// UpdateModelInput is UpdateModelMutationInput.
type UpdateModelInput struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Provider    string       `json:"provider"`
	NamePattern string       `json:"namePattern"`
	Costs       []TokenPrice `json:"costs"`
}

// ListCustomModels pages generativeModels and stops at the first BUILT_IN row.
func (c *Client) ListCustomModels(ctx context.Context) ([]CustomModel, error) {
	var out []CustomModel
	after := ""
	for {
		body, err := c.graphQL(ctx, listGenerativeModelsQuery, cursorVars(after))
		if err != nil {
			return nil, err
		}
		page, err := decodeGenerativeModels(body)
		if err != nil {
			return nil, err
		}
		sawBuiltIn := false
		for _, edge := range page.Edges {
			if strings.EqualFold(edge.Node.Kind, ModelKindBuiltIn) {
				sawBuiltIn = true
				continue
			}
			out = append(out, CustomModel{
				ID:          edge.Node.ID,
				Provider:    edge.Node.Provider,
				NamePattern: edge.Node.NamePattern,
				Prices:      edge.Node.TokenPrices,
			})
		}
		if sawBuiltIn || !page.PageInfo.HasNextPage {
			break
		}
		after = page.PageInfo.EndCursor
	}
	return out, nil
}

// CreateModel inserts a custom Phoenix model.
func (c *Client) CreateModel(ctx context.Context, in CreateModelInput) error {
	_, err := c.graphQL(ctx, createModelMutation, map[string]any{"input": in})
	return err
}

// UpdateModel replaces costs on an existing custom Phoenix model.
func (c *Client) UpdateModel(ctx context.Context, in UpdateModelInput) error {
	_, err := c.graphQL(ctx, updateModelMutation, map[string]any{"input": in})
	return err
}

func cursorVars(after string) map[string]any {
	if strings.TrimSpace(after) == "" {
		return map[string]any{"after": nil}
	}
	return map[string]any{"after": after}
}

type generativeModelsPage struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Edges []struct {
		Node struct {
			ID          string       `json:"id"`
			Provider    string       `json:"provider"`
			NamePattern string       `json:"namePattern"`
			Kind        string       `json:"kind"`
			TokenPrices []TokenPrice `json:"tokenPrices"`
		} `json:"node"`
	} `json:"edges"`
}

func decodeGenerativeModels(body []byte) (generativeModelsPage, error) {
	var parsed struct {
		Data struct {
			GenerativeModels generativeModelsPage `json:"generativeModels"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return generativeModelsPage{}, derrors.Wrap(err, derrors.CodeUnavailable, opDo, "decode generativeModels")
	}
	return parsed.Data.GenerativeModels, nil
}

func (c *Client) graphQL(ctx context.Context, query string, variables map[string]any) ([]byte, error) {
	if ctx == nil {
		return nil, derrors.New(derrors.CodeInvalid, opDo, "context required")
	}
	buf, err := json.Marshal(struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables,omitempty"`
	}{Query: query, Variables: variables})
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, opDo, "marshal")
	}
	// Operator-configured Phoenix base; not request-derived.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/graphql", bytes.NewReader(buf)) //nolint:gosec // G704: base URL from PHOENIX_BASE_URL
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, opDo, "request")
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.do(ctx, req)
	if err != nil {
		outbound.CloseResponse(resp)
		return nil, derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), opDo, "post").
			With("target", c.baseURL+"/graphql")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := httpx.ReadCapped(resp.Body, maxBody, opDo)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, derrors.New(httpx.StatusCode(resp.StatusCode), opDo, "graphql http").
			With("status", strconv.Itoa(resp.StatusCode)).
			With("body", httpx.Truncate(string(raw), 200))
	}
	if err := graphqlBodyError(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (c *Client) do(ctx context.Context, req *http.Request) (*http.Response, error) {
	if c.policies != nil {
		return c.policies.Do(ctx, outbound.DepPhoenix, c.http, req)
	}
	return outbound.Do(ctx, outbound.DepPhoenix, c.http, req)
}

func graphqlBodyError(body []byte) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	var parsed struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return derrors.Wrap(err, derrors.CodeUnavailable, opDo, "decode graphql errors")
	}
	if len(parsed.Errors) == 0 || strings.TrimSpace(parsed.Errors[0].Message) == "" {
		return nil
	}
	return derrors.New(derrors.CodeInvalid, opDo, "graphql").
		With("graphql", parsed.Errors[0].Message)
}
