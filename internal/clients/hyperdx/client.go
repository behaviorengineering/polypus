// Package hyperdx is the production HyperDX search API client for span counts.
package hyperdx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/behaviorengineering/polypus/internal/clients/httpx"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/outbound"
)

const (
	opCreate   = "hyperdx.CreateClient"
	opSearch   = "hyperdx.SearchCount"
	maxBody    = 4 << 20
	maxResults = 10000
)

// Config is HyperDX API access.
type Config struct {
	BaseURL  string
	APIKey   string
	HTTP     *http.Client
	Policies *outbound.Policies
}

// CreateClient builds a Client.
func (c Config) CreateClient() (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return nil, derrors.New(derrors.CodeInvalid, opCreate, "hyperdx base URL required")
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

// Client calls HyperDX search v2.
type Client struct {
	baseURL  string
	apiKey   string
	http     *http.Client
	policies *outbound.Policies

	traceSourceID string
	traceSourceAt time.Time
}

type searchPayload struct {
	SourceID      string `json:"sourceId"`
	StartTime     string `json:"startTime"`
	EndTime       string `json:"endTime"`
	Where         string `json:"where"`
	WhereLanguage string `json:"whereLanguage"`
	Select        string `json:"select"`
	MaxResults    int    `json:"maxResults"`
}

type source struct {
	ID   string `json:"id"`
	HID  string `json:"_id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (s source) sourceID() string {
	if id := strings.TrimSpace(s.ID); id != "" {
		return id
	}
	return strings.TrimSpace(s.HID)
}

// Count returns how many spans match where between start and end (RFC3339).
func (c *Client) Count(ctx context.Context, start, end time.Time, where string) (int, error) {
	const op = opSearch
	if ctx == nil {
		return 0, derrors.New(derrors.CodeInvalid, op, "context required")
	}
	sourceID, err := c.traceSource(ctx)
	if err != nil {
		return 0, err
	}
	buf, err := json.Marshal(searchPayload{
		SourceID:      sourceID,
		StartTime:     start.UTC().Format(time.RFC3339),
		EndTime:       end.UTC().Format(time.RFC3339),
		Where:         where,
		WhereLanguage: "sql",
		Select:        "TraceId",
		MaxResults:    maxResults,
	})
	if err != nil {
		return 0, derrors.Wrap(err, derrors.CodeInternal, op, "marshal")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v2/search", bytes.NewReader(buf))
	if err != nil {
		return 0, derrors.Wrap(err, derrors.CodeInternal, op, "request")
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.do(ctx, req)
	if err != nil {
		outbound.CloseResponse(resp)
		return 0, derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), op, "post")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := httpx.ReadCapped(resp.Body, maxBody, op)
	if err != nil {
		return 0, err
	}
	if resp.StatusCode == http.StatusUnauthorized && c.apiKey == "" {
		return 0, derrors.New(derrors.CodeUnavailable, op, "hyperdx unauthorized")
	}
	if resp.StatusCode == http.StatusNotFound {
		return 0, derrors.New(derrors.CodeUnavailable, op, "hyperdx search api missing")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, derrors.New(httpx.StatusCode(resp.StatusCode), op, "hyperdx search http").
			With("body", httpx.Truncate(string(raw), 200))
	}
	rows, err := decodeListOrData[json.RawMessage](raw)
	if err != nil {
		return 0, derrors.Wrap(err, derrors.CodeUnavailable, op, "decode")
	}
	return len(rows), nil
}

func (c *Client) traceSource(ctx context.Context) (string, error) {
	const op = "hyperdx.traceSource"
	if c.traceSourceID != "" && time.Since(c.traceSourceAt) < 10*time.Minute {
		return c.traceSourceID, nil
	}
	var last error
	for _, path := range []string{"/api/v2/sources", "/api/sources"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
		if err != nil {
			return "", derrors.Wrap(err, derrors.CodeInternal, op, "request")
		}
		if c.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
		resp, err := c.do(ctx, req)
		if err != nil {
			outbound.CloseResponse(resp)
			return "", err
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		_ = resp.Body.Close()
		if readErr != nil {
			return "", derrors.Wrap(readErr, derrors.CodeUnavailable, op, "read")
		}
		if resp.StatusCode == http.StatusNotFound ||
			(resp.StatusCode == http.StatusUnauthorized && c.apiKey == "") {
			last = derrors.New(derrors.CodeUnavailable, op, "hyperdx sources unavailable")
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", derrors.New(httpx.StatusCode(resp.StatusCode), op, "sources http")
		}
		sources, err := decodeListOrData[source](raw)
		if err != nil {
			return "", derrors.Wrap(err, derrors.CodeUnavailable, op, "decode sources")
		}
		id := pickTraceSource(sources)
		if id == "" {
			return "", derrors.New(derrors.CodeUnavailable, op, "no trace source")
		}
		c.traceSourceID = id
		c.traceSourceAt = time.Now()
		return id, nil
	}
	if last != nil {
		return "", last
	}
	return "", derrors.New(derrors.CodeUnavailable, op, "sources unavailable")
}

func pickTraceSource(sources []source) string {
	for _, s := range sources {
		k := strings.ToLower(s.Kind)
		n := strings.ToLower(s.Name)
		if k == "trace" || strings.Contains(n, "trace") {
			return s.sourceID()
		}
	}
	for _, s := range sources {
		if id := s.sourceID(); id != "" {
			return id
		}
	}
	return ""
}

func decodeListOrData[T any](body []byte) ([]T, error) {
	var list []T
	if err := json.Unmarshal(body, &list); err == nil {
		return list, nil
	}
	var wrapped struct {
		Data []T `json:"data"`
	}
	if err := json.Unmarshal(body, &wrapped); err != nil {
		return nil, fmt.Errorf("decode list: %w", err)
	}
	return wrapped.Data, nil
}

func (c *Client) do(ctx context.Context, req *http.Request) (*http.Response, error) {
	if c.policies != nil {
		return c.policies.Do(ctx, outbound.DepHealth, c.http, req)
	}
	return outbound.Do(ctx, outbound.DepHealth, c.http, req)
}
