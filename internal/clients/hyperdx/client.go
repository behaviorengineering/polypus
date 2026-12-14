// Package hyperdx is the production HyperDX search API client for span counts.
package hyperdx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/behaviorengineering/polypus/internal/clients/httpx"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/outbound"
)

const (
	opCreate     = "hyperdx.CreateClient"
	opSearch     = "hyperdx.SearchCount"
	opClickhouse = "hyperdx.ClickhouseCount"
	maxBody      = 4 << 20
	maxResults   = 10000
	tracesTable  = "default.otel_traces"
)

var errSearchAPIMissing = errors.New("hyperdx search api missing")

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

// Client calls HyperDX search v2, then ClickHouse proxy on ClickStack 2.47.
type Client struct {
	baseURL  string
	apiKey   string
	http     *http.Client
	policies *outbound.Policies

	traceSourceID string
	traceSourceAt time.Time
	connectionID  string
	connectionAt  time.Time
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
	if _, ok := ctx.Deadline(); !ok {
		return 0, derrors.New(derrors.CodeInvalid, op, "deadline required")
	}
	n, err := c.countSearchV2(ctx, start, end, where)
	if err == nil {
		return n, nil
	}
	if !isSearchAPIMissing(err) {
		return 0, err
	}
	n, chErr := c.countClickhouse(ctx, start, end, where)
	if chErr != nil {
		return 0, derrors.Wrap(chErr, derrors.CodeOr(chErr, derrors.CodeUnavailable), op, "clickhouse proxy after search missing")
	}
	return n, nil
}

func isSearchAPIMissing(err error) bool {
	return errors.Is(err, errSearchAPIMissing)
}

func (c *Client) countSearchV2(ctx context.Context, start, end time.Time, where string) (int, error) {
	const op = opSearch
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
	c.setAuth(req)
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
		return 0, derrors.Wrap(errSearchAPIMissing, derrors.CodeUnavailable, op, "hyperdx search api missing")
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

func (c *Client) countClickhouse(ctx context.Context, start, end time.Time, where string) (int, error) {
	const op = opClickhouse
	sql, err := clickhouseCountSQL(start, end, where)
	if err != nil {
		return 0, err
	}
	connID, err := c.clickhouseConnection(ctx)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/clickhouse-proxy", strings.NewReader(sql))
	if err != nil {
		return 0, derrors.Wrap(err, derrors.CodeInternal, op, "request")
	}
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("x-hyperdx-connection-id", connID)
	c.setAuth(req)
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
	if resp.StatusCode == http.StatusNotFound {
		return 0, derrors.New(derrors.CodeUnavailable, op, "hyperdx clickhouse proxy missing")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, derrors.New(httpx.StatusCode(resp.StatusCode), op, "clickhouse proxy http").
			With("body", httpx.Truncate(string(raw), 200))
	}
	n, err := parseClickhouseCount(raw)
	if err != nil {
		return 0, derrors.Wrap(err, derrors.CodeUnavailable, op, "parse count")
	}
	return n, nil
}

func clickhouseCountSQL(start, end time.Time, where string) (string, error) {
	const op = opClickhouse
	w := strings.TrimSpace(where)
	if w == "" {
		w = "1"
	}
	if strings.Contains(w, ";") || strings.Contains(w, "--") || strings.Contains(w, "/*") {
		return "", derrors.New(derrors.CodeInvalid, op, "unsafe where")
	}
	w = strings.ReplaceAll(w, "openinference_span_kind", "SpanAttributes['openinference.span.kind']")
	w = strings.ReplaceAll(w, "StatusCode = 'ERROR'", "upperUTF8(StatusCode) = 'ERROR'")
	startLit := start.UTC().Format("2006-01-02 15:04:05.000000000")
	endLit := end.UTC().Format("2006-01-02 15:04:05.000000000")
	return fmt.Sprintf(
		"SELECT count() FROM %s WHERE Timestamp >= parseDateTime64BestEffort('%s', 9, 'UTC') AND Timestamp < parseDateTime64BestEffort('%s', 9, 'UTC') AND (%s)",
		tracesTable, startLit, endLit, w,
	), nil
}

func parseClickhouseCount(raw []byte) (int, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("clickhouse count %q: %w", s, err)
	}
	return n, nil
}

func (c *Client) clickhouseConnection(ctx context.Context) (string, error) {
	const op = opClickhouse
	if c.connectionID != "" && time.Since(c.connectionAt) < 10*time.Minute {
		return c.connectionID, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/connections", nil)
	if err != nil {
		return "", derrors.Wrap(err, derrors.CodeInternal, op, "request")
	}
	c.setAuth(req)
	resp, err := c.do(ctx, req)
	if err != nil {
		outbound.CloseResponse(resp)
		return "", derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), op, "connections")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if readErr != nil {
		return "", derrors.Wrap(readErr, derrors.CodeUnavailable, op, "read connections")
	}
	if resp.StatusCode == http.StatusNotFound {
		return "", derrors.New(derrors.CodeUnavailable, op, "hyperdx connections missing")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", derrors.New(httpx.StatusCode(resp.StatusCode), op, "connections http")
	}
	conns, err := decodeListOrData[source](raw)
	if err != nil {
		return "", derrors.Wrap(err, derrors.CodeUnavailable, op, "decode connections")
	}
	for _, row := range conns {
		if id := row.sourceID(); id != "" {
			c.connectionID = id
			c.connectionAt = time.Now()
			return id, nil
		}
	}
	return "", derrors.New(derrors.CodeUnavailable, op, "no clickhouse connection")
}

func (c *Client) setAuth(req *http.Request) {
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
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
