// Package switchyardmetrics GETs Switchyard Prometheus text from /metrics.
package switchyardmetrics

import (
	"context"
	"net/http"
	"strings"

	"github.com/behaviorengineering/polypus/internal/clients/httpx"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/outbound"
)

const (
	opFetch = "switchyardmetrics.Fetch"
	maxBody = 4 << 20
	depName = "switchyard-metrics"
)

// Client GETs Prometheus text from a Switchyard base URL.
type Client struct {
	http httpx.HTTP
	url  string
}

// Config builds a Client.
type Config struct {
	MetricsURL string
	HTTPClient *http.Client
	Policies   *outbound.Policies
}

// CreateClient validates cfg and returns a GET client for Switchyard /metrics.
func (cfg Config) CreateClient() (*Client, error) {
	url := strings.TrimSpace(cfg.MetricsURL)
	if url == "" {
		return nil, derrors.New(derrors.CodeInvalid, opFetch, "metrics URL required")
	}
	if cfg.HTTPClient == nil {
		return nil, derrors.New(derrors.CodeInvalid, opFetch, "http client required")
	}
	return &Client{
		url: url,
		http: httpx.HTTP{
			Client:   cfg.HTTPClient,
			Policies: cfg.Policies,
			Dep:      depName,
		},
	}, nil
}

// Fetch returns the Prometheus text body from MetricsURL.
func (c *Client) Fetch(ctx context.Context) ([]byte, error) {
	if c == nil {
		return nil, derrors.New(derrors.CodeInvalid, opFetch, "client nil")
	}
	return httpx.GetBytes(ctx, c.http, httpx.JSONGet{Op: opFetch, URL: c.url, MaxBody: maxBody})
}
