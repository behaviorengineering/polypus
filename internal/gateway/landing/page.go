package landing

import (
	"bytes"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/behaviorengineering/polypus/internal/buildinfo"
	"github.com/behaviorengineering/polypus/internal/config"
	"github.com/behaviorengineering/polypus/internal/gateway/assets"
	"github.com/behaviorengineering/polypus/internal/gateway/httpreq"
)

// BannerPath is the public URL of the landing banner.
const BannerPath = "/media/banner.webp"

// Public hrefs the landing page advertises. They must match the gateway route table
// (TestLandingHrefsMatchRouteTable).
const (
	HrefOpsGraphs        = "/v1/ops/graphs"
	EchartsPath          = "/media/echarts.min.js"
	HrefAPIs             = "/v1/apis"
	HrefOpenAIModels     = "/v1/apis/openai/models"
	HrefSystemOneModels  = "/v1/apis/systemone/models"
	HrefAdminModelsAllow = "/v1/admin/models/allow"
	HrefHealthBackends   = "/health/backends"
	HrefHealthUpstreams  = "/health/upstreams"
)

// The Polypus site, linked from the page header.
const landingDocsURL = "https://behaviorengineering.github.io/polypus/"

type landingLink struct {
	Href        string
	Title       string
	Description string
}

type landingPageData struct {
	ModelLinks []landingLink
	OpsLinks   []landingLink
	OTLPNote   string
	Version    string
}

// The Polypus mark: the eye from internal/gateway/assets/banner.webp, as drawn for the site (site/assets/polypus-eye.svg).
const landingEyeSVG = `<svg viewBox="-54 -54 108 108" fill="none" stroke="currentColor" stroke-linecap="round" aria-hidden="true">` +
	`<ellipse cx="0" cy="0" rx="41" ry="44.5" stroke-width="13"/><circle cx="0" cy="4" r="10" fill="currentColor" stroke="none"/>` +
	`<path d="M7.3 -22.3A23.5 23.5 0 0 1 20.8 -11" stroke-width="7"/></svg>`

// The same mark in the brand purple, URL-encoded for a data: favicon.
const landingEyeFavicon = `%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='-54 -54 108 108' fill='none' stroke='%23bd50d1' stroke-linecap='round'%3E` +
	`%3Cellipse rx='41' ry='44.5' stroke-width='13'/%3E%3Ccircle cy='4' r='10' fill='%23bd50d1' stroke='none'/%3E` +
	`%3Cpath d='M7.3 -22.3A23.5 23.5 0 0 1 20.8 -11' stroke-width='7'/%3E%3C/svg%3E`

const landingPageTmpl = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Polypus</title>
<link rel="icon" href="data:image/svg+xml,` + landingEyeFavicon + `">
<style>
:root {
  --brand: #bd50d1; --brand-strong: #9b2fb2; --bg: #120c15; --card: #1a1220; --card-hi: #221829;
  --line: #2c2232; --fg: #ece4f0; --muted: #a99bb0; --link: #f3e8f6; --link-hover: #e8c4ff; --code: #0e0911;
  --heading: "Montserrat", system-ui, sans-serif;
}
* { box-sizing: border-box; }
html, body { margin: 0; min-height: 100%; }
body {
  background: radial-gradient(900px 380px at 50% -80px, rgba(189, 80, 209, 0.22), transparent 70%), var(--bg);
  color: var(--fg); font: 15px/1.55 system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; -webkit-font-smoothing: antialiased;
}
a { color: var(--link); text-decoration: none; }
header.top { border-bottom: 1px solid var(--line); background: rgba(29, 19, 33, 0.85); }
header.top .inner { display: flex; align-items: center; gap: 12px; max-width: 64rem; margin: 0 auto; padding: 0.8rem 1.25rem; }
.wordmark { display: flex; align-items: center; gap: 8px; color: #fff; font: 500 1.25rem/1 var(--heading); letter-spacing: -0.02em; }
.wordmark svg { width: 24px; height: 24px; color: var(--brand); }
.pill { padding: 2px 9px; border: 1px solid var(--line); border-radius: 999px; color: var(--muted); font-size: 0.78rem; }
.top-links { margin-left: auto; display: flex; gap: 1rem; align-items: center; }
.top-links a { color: var(--muted); font-size: 0.9rem; }
.top-links a:hover { color: #fff; }
main { max-width: 64rem; margin: 0 auto; padding: 1.75rem 1.25rem 3rem; }
.intro, .layout { display: grid; grid-template-columns: 1fr 1fr; gap: 1.25rem 3rem; }
.intro { align-items: center; }
.layout { align-items: start; }
@media (max-width: 760px) { .intro, .layout { grid-template-columns: 1fr; } }
hr.divider { margin: 2rem 0; border: 0; border-top: 1px solid var(--line); }
.col { display: grid; gap: 2rem; min-width: 0; }
img.banner { display: block; width: 100%; height: auto; mix-blend-mode: screen; filter: brightness(0.92) contrast(1.35);
  -webkit-mask-image: radial-gradient(ellipse 62% 64% at 50% 50%, #000 62%, transparent 100%);
  mask-image: radial-gradient(ellipse 62% 64% at 50% 50%, #000 62%, transparent 100%); }
h2 { margin: 0 0 0.6rem; color: var(--brand); font: 600 0.74rem/1.4 var(--heading); letter-spacing: 0.12em; text-transform: uppercase; }
ul { list-style: none; padding: 0; margin: 0 -0.6rem; }
li a { display: block; padding: 0.6rem; border-radius: 8px; }
li a:hover { background: var(--card-hi); }
li a .title { color: var(--link); font-weight: 600; }
li a:hover .title { color: var(--link-hover); }
li a .title::after { content: " \2192"; color: var(--brand); opacity: 0; transition: opacity 0.15s; }
li a:hover .title::after { opacity: 1; }
p.desc { margin: 0.2rem 0 0; color: var(--muted); font-size: 0.88rem; }
pre.note { margin: 0; padding: 0.8rem; border: 1px solid var(--line); border-radius: 8px; background: var(--code); color: #d9cbe0;
  font: 0.8rem/1.6 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; overflow-x: auto; white-space: pre; }
section.allow h2 { margin-bottom: 0.9rem; }
#allow-form label { display: block; margin-bottom: 0.8rem; color: var(--muted); font-size: 0.85rem; }
#allow-form input { display: block; width: 100%; margin-top: 0.3rem; padding: 0.55rem 0.7rem; border: 1px solid var(--line); border-radius: 8px;
  background: var(--code); color: var(--fg); font: inherit; }
#allow-form input:focus { outline: none; border-color: var(--brand); box-shadow: 0 0 0 3px rgba(189, 80, 209, 0.25); }
#allow-form button { margin-top: 0.3rem; padding: 0.55rem 1.1rem; border: 0; border-radius: 999px; background: var(--brand); color: #fff;
  font: 600 0.9rem system-ui, sans-serif; cursor: pointer; }
#allow-form button:hover { background: var(--brand-strong); }
#allow-result { margin: 1rem 0 0; padding: 0.8rem; border: 1px solid var(--line); border-radius: 8px; background: var(--code); color: #d9cbe0;
  font: 0.8rem/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; white-space: pre-wrap; overflow-x: auto; }
#allow-result:empty { display: none; }
footer.version-footer { max-width: 64rem; margin: 0 auto; padding: 1.25rem; border-top: 1px solid var(--line); color: var(--muted); font-size: 0.8rem; text-align: center; }
footer.version-footer a { color: var(--muted); text-decoration: underline; }
.tabs { display: flex; gap: 0.5rem; max-width: 64rem; margin: 0 auto; padding: 1rem 1.25rem 0; }
.tab { background: var(--card); border: 1px solid var(--line); color: var(--fg); padding: 0.45rem 1rem; border-radius: 999px; cursor: pointer; font: inherit; }
.tab[aria-selected="true"] { border-color: var(--brand); background: rgba(189, 80, 209, 0.15); color: #fff; }
.panel-graphs { display: none; }
.panel-overview.active { display: block; }
.panel-graphs.active { display: block; }
.graph-grid { display: grid; gap: 1rem; grid-template-columns: repeat(auto-fill, minmax(280px, 1fr)); max-width: 64rem; margin: 0 auto; padding: 1rem 1.25rem 2rem; }
.graph-card { background: var(--card); border: 1px solid var(--line); border-radius: 12px; padding: 0.75rem; min-height: 220px; }
.graph-card h3 { margin: 0 0 0.5rem; font-size: 0.95rem; font-weight: 600; }
.graph-chart { width: 100%; height: 180px; }
.graph-note { color: var(--muted); font-size: 0.8rem; margin: 0; white-space: pre-wrap; }
</style>
</head>
<body>
<header class="top"><div class="inner">
<span class="wordmark">` + landingEyeSVG + `polypus</span><span class="pill">gateway</span>
<nav class="top-links" aria-label="Gateway">
<a href="#graphs">Graphs</a>
<a href="` + landingDocsURL + `">Docs</a>
</nav>
</div></header>
<main>
<nav class="tabs" role="tablist" aria-label="Gateway sections">
<button type="button" class="tab" role="tab" id="tab-overview" aria-controls="panel-overview" aria-selected="true">Overview</button>
<button type="button" class="tab" role="tab" id="tab-graphs" aria-controls="graphs" aria-selected="false">Graphs</button>
</nav>
<div id="panel-overview" class="panel-overview active">
<div class="intro">
<div class="hero"><img class="banner" src="` + BannerPath + `" width="1536" height="753" alt="Polypus"></div>
<section class="allow">
<h2>Allow model (inventory check)</h2>
<form id="allow-form">
<label>Backend <input name="backend" autocomplete="off" required placeholder="cf_local"></label>
<label>Model <input name="model" autocomplete="off" required placeholder="@cf/..."></label>
<button type="submit">Add to allow list</button>
</form>
<pre id="allow-result"></pre>
</section>
</div>
<hr class="divider">
<div class="layout">
<div class="col col-models">
<nav aria-label="Models and APIs">
<h2>Models</h2>
<ul>
{{range .ModelLinks}}<li><a href="{{.Href}}"><span class="title">{{.Title}}</span><p class="desc">{{.Description}}</p></a></li>
{{end}}
</ul>
</nav>
</div>
<div class="col col-ops">
<nav aria-label="Health and observability">
<h2>Health &amp; collectors</h2>
<ul>
{{range .OpsLinks}}<li><a href="{{.Href}}"><span class="title">{{.Title}}</span><p class="desc">{{.Description}}</p></a></li>
{{end}}
</ul>
</nav>
{{if .OTLPNote}}<section class="notes" aria-label="OpenTelemetry endpoints">
<h2>Notes</h2>
<pre class="note">{{.OTLPNote}}</pre>
</section>{{end}}
</div>
</div>
</div>
<div id="graphs" class="panel-graphs" role="tabpanel" aria-labelledby="tab-graphs">
<div id="graph-grid" class="graph-grid" aria-live="polite"></div>
</div>
</main>
<footer class="version-footer" aria-label="Gateway version">Polypus {{.Version}} · <a href="` + landingDocsURL + `">behaviorengineering.github.io/polypus</a></footer>
<script src="` + EchartsPath + `"></script>
<script>
(function () {
  var form = document.getElementById('allow-form');
  var out = document.getElementById('allow-result');
  if (!form || !out) return;
  form.addEventListener('submit', function (e) {
    e.preventDefault();
    var fd = new FormData(form);
    var payload = { backend: String(fd.get('backend') || '').trim(), model: String(fd.get('model') || '').trim() };
    out.textContent = 'Sending…';
    fetch('` + HrefAdminModelsAllow + `', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    }).then(function (res) {
      return res.text().then(function (text) {
        out.textContent = res.status + ' ' + text;
      });
    }).catch(function (err) {
      out.textContent = String(err);
    });
  });
})();
(function () {
  var tabOverview = document.getElementById('tab-overview');
  var tabGraphs = document.getElementById('tab-graphs');
  var panelOverview = document.getElementById('panel-overview');
  var panelGraphs = document.getElementById('graphs');
  var grid = document.getElementById('graph-grid');
  if (!tabOverview || !tabGraphs || !panelOverview || !panelGraphs) return;
  function selectTab(which) {
    var graphs = which === 'graphs';
    tabOverview.setAttribute('aria-selected', graphs ? 'false' : 'true');
    tabGraphs.setAttribute('aria-selected', graphs ? 'true' : 'false');
    panelOverview.classList.toggle('active', !graphs);
    panelGraphs.classList.toggle('active', graphs);
    if (graphs) {
      if (location.hash !== '#graphs') {
        history.replaceState(null, '', '#graphs');
      }
      loadGraphs();
      return;
    }
    if (location.hash === '#graphs') {
      history.replaceState(null, '', location.pathname + location.search);
    }
  }
  function applyHash() {
    selectTab(location.hash === '#graphs' ? 'graphs' : 'overview');
  }
  tabOverview.addEventListener('click', function () { selectTab('overview'); });
  tabGraphs.addEventListener('click', function () { selectTab('graphs'); });
  window.addEventListener('hashchange', applyHash);
  applyHash();
  function loadGraphs() {
    if (!grid || grid.dataset.loaded === '1') return;
    grid.textContent = 'Loading…';
    fetch('` + HrefOpsGraphs + `', { credentials: 'same-origin' }).then(function (res) {
      return res.json();
    }).then(function (payload) {
      grid.textContent = '';
      grid.dataset.loaded = '1';
      (payload.cards || []).forEach(function (card) {
        var el = document.createElement('article');
        el.className = 'graph-card';
        var h = document.createElement('h3');
        h.textContent = card.title || card.id;
        el.appendChild(h);
        var chart = document.createElement('div');
        chart.className = 'graph-chart';
        el.appendChild(chart);
        grid.appendChild(el);
        if (typeof echarts === 'undefined') {
          var p = document.createElement('p');
          p.className = 'graph-note';
          p.textContent = card.message || 'Charts unavailable';
          el.appendChild(p);
          return;
        }
        var instance = echarts.init(chart, 'dark');
        if (card.status === 'not-a-chart' || card.status === 'empty') {
          instance.setOption({ graphic: { type: 'text', left: 'center', top: 'middle', style: { text: card.message || card.status, fill: '#a99bb0', fontSize: 12 } } });
          return;
        }
        if (card.status === 'live' && card.poll_href) {
          fetch(card.poll_href, { credentials: 'same-origin' }).then(function (r) { return r.text(); }).then(function (text) {
            instance.setOption({ graphic: { type: 'text', left: 'center', top: 'middle', style: { text: text.slice(0, 400), fill: '#d9cbe0', fontSize: 11, width: 240, overflow: 'break' } } });
          }).catch(function () {
            instance.setOption({ graphic: { type: 'text', left: 'center', top: 'middle', style: { text: 'Live poll failed', fill: '#a99bb0' } } });
          });
          return;
        }
        var series = (card.series || []).map(function (s) {
          return { name: s.name, type: 'line', data: (s.points || []).map(function (p) { return p.y; }) };
        });
        var labels = ((card.series && card.series[0] && card.series[0].points) || []).map(function (p) { return p.x; });
        instance.setOption({
          tooltip: { trigger: 'axis' },
          legend: { textStyle: { color: '#a99bb0' } },
          grid: { left: 40, right: 16, top: 32, bottom: 28 },
          xAxis: { type: 'category', data: labels, axisLabel: { color: '#a99bb0', fontSize: 10 } },
          yAxis: { type: 'value', axisLabel: { color: '#a99bb0' } },
          series: series
        });
        if ((!card.series || !card.series.length) && card.message) {
          instance.setOption({ graphic: { type: 'text', left: 'center', top: 'middle', style: { text: card.message, fill: '#a99bb0', fontSize: 12 } } });
        }
      });
    }).catch(function (err) {
      grid.textContent = String(err);
    });
  }
})();
</script>
</body>
</html>`

var landingPageTemplate = template.Must(
	template.New("landing").Parse(landingPageTmpl),
)

func landingPageDataForRequest(r *http.Request, cfg config.RouterConfig) landingPageData {
	return landingPageData{
		ModelLinks: landingModelLinks(cfg),
		OpsLinks:   landingOpsLinks(r),
		OTLPNote:   landingOTLPNote(r),
		Version:    buildinfo.Version,
	}
}

func landingModelLinks(cfg config.RouterConfig) []landingLink {
	links := []landingLink{
		{
			Href:        HrefAPIs,
			Title:       "API catalog",
			Description: "Discovery index with model list URLs for each API surface.",
		},
		{
			Href:        HrefOpenAIModels,
			Title:       "OpenAI models (enabled)",
			Description: "Chat, vision, embed, audio, and router models allowed on this gateway.",
		},
	}
	if cfg.EffectiveSystemOneBackend() != "" {
		links = append(links, landingLink{
			Href:        HrefSystemOneModels,
			Title:       "SystemOne models",
			Description: "TypeSafe and JEV decider models (POST /v1/systemone).",
		})
	}
	return links
}

func landingOpsLinks(r *http.Request) []landingLink {
	links := []landingLink{
		{
			Href:        HrefHealthBackends,
			Title:       "Backend health",
			Description: "Probes each configured backend (and Switchyard when enabled).",
		},
		{
			Href:        HrefHealthUpstreams,
			Title:       "Upstream breakers",
			Description: "Circuit-breaker state without dialing leaf backends.",
		},
	}
	return append(links, landingObservabilityUILinks(r)...)
}

func landingHostPortURL(r *http.Request, port string) string {
	// Homelab Tailscale Serve terminates HTTPS on these UI ports; local make serve is HTTP.
	return httpreq.Scheme(r) + "://" + httpreq.Hostname(r) + ":" + port
}

func landingOTLPEndpointURL(r *http.Request, port string) string {
	// Homelab landing is HTTPS (Tailscale Serve); local make serve is HTTP.
	return httpreq.Scheme(r) + "://" + httpreq.Hostname(r) + ":" + port
}

// Ports of the local observability stack the landing page links to.
const (
	phoenixUIPort = "6006"
	hyperdxUIPort = "8080"
	otlpGRPCPort  = "4317"
	otlpHTTPPort  = "4318"
)

func landingObservabilityUILinks(r *http.Request) []landingLink {
	return []landingLink{
		{
			Href:        landingHostPortURL(r, phoenixUIPort) + "/",
			Title:       "Phoenix (Arize)",
			Description: "OpenInference LLM traces for chat and router spans.",
		},
		{
			Href:        landingHostPortURL(r, hyperdxUIPort) + "/",
			Title:       "HyperDX (OpenTelemetry)",
			Description: "APM traces and logs.",
		},
	}
}

func landingOTLPNote(r *http.Request) string {
	grpc := landingOTLPEndpointURL(r, otlpGRPCPort)
	httpURL := landingOTLPEndpointURL(r, otlpHTTPPort)
	return "OTEL_EXPORTER_OTLP_ENDPOINT\n" +
		"grpc: " + grpc + "\n" +
		"http: " + httpURL
}

// WritePage renders the landing HTML. The caller has already accepted GET or HEAD.
func WritePage(w http.ResponseWriter, r *http.Request, cfg config.RouterConfig, log *slog.Logger) {
	// Render before the status goes out, so a template error is a 500, not a cut-off 200.
	var page bytes.Buffer
	if err := landingPageTemplate.Execute(&page, landingPageDataForRequest(r, cfg)); err != nil {
		if log != nil {
			log.Warn("polypus: landing page render failed", "err", err)
		}
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(page.Len()))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := page.WriteTo(w); err != nil && log != nil {
		log.Debug("polypus: landing page write failed", "err", err)
	}
}

// WriteBanner serves the brand banner. The caller has already accepted GET or HEAD.
func WriteBanner(w http.ResponseWriter, r *http.Request, log *slog.Logger) {
	banner := assets.BannerWebP()
	w.Header().Set("Content-Type", "image/webp")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(banner)))
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(banner); err != nil && log != nil {
		log.Debug("polypus: banner write failed", "err", err)
	}
}
