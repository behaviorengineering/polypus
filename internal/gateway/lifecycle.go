package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/behaviorengineering/polypus/internal/clients/switchyardmetrics"
	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/observability"
	"github.com/behaviorengineering/polypus/internal/rollup"
	"github.com/behaviorengineering/polypus/internal/switchyard"
)

// Close releases the router the gateway built (its Bifrost workers and pooled
// connections); a router injected with withRouter belongs to the caller and stays
// open. Close runs once: later calls do nothing. It always returns nil.
func (g *gatewayHandler) Close() error {
	if g == nil {
		return nil
	}
	if g.rollup != nil {
		if err := g.rollup.Close(); err != nil && g.log != nil {
			g.log.Warn("polypus: rollup close", "err", err)
		}
	}
	if g.closeRouter == nil {
		return nil
	}
	g.closeOnce.Do(g.closeRouter)
	return nil
}

// ListenAndServe prepares the gateway (Switchyard routes, credential probes, models
// warmup), then serves on opts.ListenAddr() until ctx is done, and shuts down
// gracefully. The caller owns process signals (signal.NotifyContext).
func ListenAndServe(ctx context.Context, opts config.ServeOptions, options ...HandlerOption) error {
	if ctx == nil {
		return derrors.New(derrors.CodeInvalid, "gateway.ListenAndServe", "context is required")
	}
	// Process entry: a wall clock first, so a later WithClock from the host still wins.
	options = append([]HandlerOption{WithClock(func() time.Time { return time.Now().UTC() })}, options...)
	handler, g, err := newServingHandler(ctx, opts, options...)
	if err != nil {
		return err
	}
	defer func() { _ = g.Close() }()
	// The refresh loop runs for the life of the server and stops with it, before the
	// router closes: cancel it, then wait for an in-flight refresh to finish.
	refreshCtx, refreshCancel := context.WithCancel(ctx)
	waitRefresh := func() {}
	defer func() {
		refreshCancel()
		waitRefresh()
	}()
	waitRefresh, err = prepare(ctx, refreshCtx, g, opts)
	if err != nil {
		return err
	}
	// No WriteTimeout: SSE chat streams outlive any fixed write budget; the hop
	// budget and the stream idle limit bound them instead.
	return serve(ctx, &http.Server{
		Addr:              opts.ListenAddr(),
		Handler:           observability.WrapHandler(handler, g.traceSkipPaths),
		ReadHeaderTimeout: 30 * time.Second,
		ReadTimeout:       serverReadTimeout,
		IdleTimeout:       serverIdleTimeout,
	})
}

// newServingHandler builds the public handler and the gateway behind it.
func newServingHandler(ctx context.Context, opts config.ServeOptions, options ...HandlerOption) (Handler, *gatewayHandler, error) {
	handler, err := newHandler(ctx, opts, options...)
	if err != nil {
		return nil, nil, err
	}
	g, ok := gatewayFromHandler(handler)
	if !ok {
		_ = handler.Close()
		return nil, nil, derrors.New(derrors.CodeInternal, "gateway.ListenAndServe", "unexpected handler type").
			With("type", fmt.Sprintf("%T", handler))
	}
	return handler, g, nil
}

// prepare does the startup work before the server accepts traffic: it writes the
// Switchyard routes, probes remote credentials, warms the models inventory and starts
// its refresh loop on refreshCtx. wait blocks until that loop has stopped; it is never
// nil.
func prepare(ctx, refreshCtx context.Context, g *gatewayHandler, opts config.ServeOptions) (wait func(), err error) {
	wait = func() {}
	if err := writeSwitchyardConfig(g, opts); err != nil {
		return wait, err
	}
	probeCtx, probeCancel := context.WithTimeout(ctx, g.health.probeTimeout)
	defer probeCancel()
	if err := probeRemoteCredentials(probeCtx, g.registry.Config(), g.clients.cf); err != nil {
		return wait, err
	}
	g.models.syncLife = refreshCtx
	if g.models.inventory.Warmup {
		// collectModelsWith sets the models pass budget, once per pass.
		g.models.warmInventory(ctx, false)
		wait = g.models.startModelsRefreshLoop(refreshCtx)
	}
	if g.rollup != nil {
		waitRollup := g.rollup.StartFlushLoop(refreshCtx)
		prev := wait
		wait = func() {
			prev()
			waitRollup()
		}
	}
	if g.rollup != nil && g.registry != nil {
		base := strings.TrimRight(strings.TrimSpace(g.registry.Config().EffectiveSwitchyardBaseURL()), "/")
		if base != "" {
			metrics, err := switchyardmetrics.Config{
				MetricsURL: base + "/metrics",
				HTTPClient: http.DefaultClient,
				Policies:   g.policies,
			}.CreateClient()
			if err != nil {
				if g.log != nil {
					g.log.Warn("polypus: switchyard metrics client", "err", err)
				}
			} else {
				scraper := &rollup.FailOpenScraper{
					Fetch:  metrics.Fetch,
					Store:  g.rollup,
					Logger: g.log,
				}
				waitScrape := scraper.RunLoop(refreshCtx, time.Minute)
				prev := wait
				wait = func() {
					prev()
					waitScrape()
				}
			}
		}
		if ing := rollup.BuildObsIngestFromEnv(g.rollup, g.policies, g.log); ing != nil {
			waitIngest := ing.RunLoop(refreshCtx, rollup.ParseObsIngestInterval())
			prev := wait
			wait = func() {
				prev()
				waitIngest()
			}
		}
	}
	return wait, nil
}

// serve listens on server.Addr and runs server until it fails or ctx is done, then
// shuts it down within shutdownTimeout.
func serve(ctx context.Context, server *http.Server) error {
	addr := server.Addr
	if addr == "" {
		addr = ":http" // What http.Server.ListenAndServe listens on.
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return derrors.Wrap(err, derrors.CodeUnavailable, "gateway.serve", "listen").With("addr", addr)
	}
	return serveOn(ctx, server, ln)
}

// serveOn runs server on ln (which it closes) until it fails or ctx is done.
func serveOn(ctx context.Context, server *http.Server, ln net.Listener) error {
	errCh := make(chan error, 1)
	go func() {
		errCh <- server.Serve(ln)
	}()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return derrors.Wrap(err, derrors.CodeUnavailable, "gateway.serve", "serve").With("addr", ln.Addr().String())
	case <-ctx.Done():
		// ctx is already done, so the shutdown budget hangs off a detached copy.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return derrors.Wrap(err, derrors.CodeInternal, "gateway.serve", "shutdown")
		}
		return nil
	}
}

// writeSwitchyardConfig renders Switchyard TOML from the live router config (process startup).
func writeSwitchyardConfig(g *gatewayHandler, opts config.ServeOptions) error {
	const op = "gateway.writeSwitchyardConfig"
	if g == nil || g.registry == nil {
		return derrors.New(derrors.CodeNotReady, op, "router not configured")
	}
	if _, err := switchyard.WriteConfigIfNeeded(g.registry.Config(), opts.GatewayBaseURL()); err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, op, "switchyard render")
	}
	return nil
}

const (
	// serverReadTimeout bounds reading one request, headers and body: a 26 MiB
	// audio upload on a slow link fits; a client that stalls mid-body does not.
	serverReadTimeout = 5 * time.Minute
	// serverIdleTimeout reaps idle keep-alive connections.
	serverIdleTimeout = 2 * time.Minute
	// shutdownTimeout bounds the graceful drain once ctx is done.
	shutdownTimeout = 15 * time.Second
)
