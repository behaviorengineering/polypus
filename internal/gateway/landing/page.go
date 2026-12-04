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
header.top .docs { margin-left: auto; color: var(--muted); font-size: 0.9rem; }
header.top .docs:hover { color: #fff; }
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
section.graphs { margin-top: 2rem; }
.graph-catalog { display: flex; flex-direction: column; gap: 2.5rem; }
.graph-concern h2 { margin: 0 0 0.35rem; }
.graph-concern-lead { margin: 0 0 1.25rem; color: var(--muted); font-size: 0.88rem; max-width: 52rem; }
.graph-concern .graph-grid { display: grid; gap: 1.25rem; grid-template-columns: 1fr; }
.graph-card { background: var(--card); border: 1px solid var(--line); border-radius: 12px; padding: 1rem; min-height: 440px; display: flex; flex-direction: column; }
.graph-card h3 { margin: 0 0 0.25rem; font-size: 1rem; font-weight: 600; color: var(--fg); }
.graph-desc { margin: 0 0 0.75rem; color: var(--muted); font-size: 0.82rem; line-height: 1.45; }
.graph-chart { width: 100%; height: 360px; flex: 1; min-height: 360px; cursor: pointer; }
.graph-links { margin: 0 0 0.75rem; font-size: 0.82rem; line-height: 1.45; }
.graph-links a { color: var(--brand); }
p.graph-note { color: var(--muted); font-size: 0.85rem; margin: 0; flex: 1; display: flex; align-items: center; justify-content: center; text-align: center; padding: 1rem; }
.graph-detail { width: min(96vw, 72rem); max-height: 96vh; padding: 1rem 1.1rem 1.2rem; border: 1px solid var(--line); border-radius: 12px; background: var(--card); color: var(--fg); }
.graph-detail::backdrop { background: rgba(8, 4, 10, 0.72); }
.graph-detail-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 0.75rem 1rem; margin-bottom: 0.5rem; }
.graph-detail-bar h3 { margin: 0; flex: 1 1 12rem; font-size: 1.05rem; font-weight: 600; }
.graph-detail-nav { display: flex; flex-wrap: wrap; gap: 0.5rem; }
.graph-detail-nav button { padding: 0.4rem 0.75rem; border: 1px solid var(--line); border-radius: 8px; background: var(--code); color: var(--fg); font: 600 0.82rem system-ui, sans-serif; cursor: pointer; }
.graph-detail-nav button:hover { border-color: var(--brand); }
.graph-detail-chart { width: 100%; height: min(70vh, 520px); min-height: 320px; }
pre.graph-note { margin: 0; flex: 1; padding: 0.75rem; border: 1px solid var(--line); border-radius: 8px; background: var(--code); color: #d9cbe0;
  font: 0.75rem/1.5 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; overflow: auto; max-height: 280px; white-space: pre-wrap; }
</style>
</head>
<body>
<header class="top"><div class="inner">
<span class="wordmark">` + landingEyeSVG + `polypus</span><span class="pill">gateway</span>
<a class="docs" href="` + landingDocsURL + `">Docs</a>
</div></header>
<main>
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
<hr class="divider">
<section id="graphs" class="graphs" aria-labelledby="graphs-heading">
<h2 id="graphs-heading">Graphs</h2>
<div id="graph-grid" class="graph-catalog" aria-live="polite"></div>
<dialog id="graph-detail" class="graph-detail" aria-labelledby="graph-detail-title">
<div class="graph-detail-bar">
<h3 id="graph-detail-title"></h3>
<div class="graph-detail-nav">
<button type="button" id="graph-detail-prev">Previous graph</button>
<button type="button" id="graph-detail-next">Next graph</button>
<button type="button" id="graph-detail-close">Close</button>
</div>
</div>
<p id="graph-detail-desc" class="graph-desc"></p>
<div id="graph-detail-chart" class="graph-detail-chart"></div>
</dialog>
</section>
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
  var catalog = document.getElementById('graph-grid');
  if (!catalog) return;
  var chartInstances = [];
  var chartCards = [];
  var detailIndex = 0;
  var detailChart = null;
  var detailDialog = document.getElementById('graph-detail');
  var detailMount = document.getElementById('graph-detail-chart');
  var detailTitle = document.getElementById('graph-detail-title');
  var detailDesc = document.getElementById('graph-detail-desc');
  var concernOrder = [
    ['phoenix-metrics', 'Phoenix Metrics', 'Cost by model and latency percentiles live in Phoenix. Token and trace counts below are daily gateway rollup totals, not Phoenix widgets.'],
    ['work', 'Work', 'Track whether easy turns stay cheap, hard turns escalate to strong models, and token spend stays inside allowance.'],
    ['behavior-engineer', 'Behavior engineer', 'Inspect composed model behaviors, hop latencies, stream rewrites, and failure dumps.'],
    ['home', 'Home', 'Verify single-address reachability, backend availability, and key isolation across devices.'],
    ['apps', 'Apps that call Polypus', 'End-to-end trace joins, client tool spans, retry behavior, and multimodal volumes from calling agents.']
  ];
  function hasSeriesPoints(card) {
    var list = card.series || [];
    for (var i = 0; i < list.length; i++) {
      if ((list[i].points || []).length) return true;
    }
    return false;
  }
  function appendNote(el, text) {
    var p = document.createElement('p');
    p.className = 'graph-note';
    p.textContent = text;
    el.appendChild(p);
  }
  function appendLinks(el, card) {
    var links = card.links || [];
    if (!links.length) return;
    var p = document.createElement('p');
    p.className = 'graph-links';
    links.forEach(function (link) {
      if (!link || !link.href) return;
      if (p.childNodes.length) p.appendChild(document.createTextNode(' · '));
      var a = document.createElement('a');
      a.href = link.href;
      a.textContent = link.label || link.href;
      a.target = '_blank';
      a.rel = 'noopener noreferrer';
      p.appendChild(a);
    });
    if (p.childNodes.length) el.appendChild(p);
  }
  function shortDay(v) {
    var s = String(v);
    if (s.length === 10 && s.charAt(4) === '-' && s.charAt(7) === '-') return s.slice(5);
    return s;
  }
  function chartOption(card, compact) {
    var labels = ((card.series[0] && card.series[0].points) || []).map(function (p) { return p.x; });
    var oneDay = labels.length === 1;
    var chartType = oneDay ? 'bar' : 'line';
    var series = (card.series || []).map(function (s) {
      var row = { name: s.name, type: chartType, data: (s.points || []).map(function (p) { return p.y; }) };
      if (!oneDay) row.showSymbol = true;
      row.symbolSize = compact ? 6 : 10;
      return row;
    });
    return {
      tooltip: {
        trigger: 'axis',
        formatter: function (items) {
          if (!items || !items.length) return '';
          var lines = [String(items[0].axisValue)];
          for (var i = 0; i < items.length; i++) {
            var n = Number(items[i].data);
            var shown = isFinite(n) ? n.toLocaleString() : String(items[i].data);
            lines.push(items[i].marker + items[i].seriesName + ': ' + shown);
          }
          return lines.join('<br/>');
        }
      },
      legend: { textStyle: { color: '#a99bb0' } },
      grid: compact
        ? { left: 48, right: 20, top: 36, bottom: 40 }
        : { left: 64, right: 28, top: 48, bottom: 56 },
      xAxis: {
        type: 'category',
        data: labels,
        axisLabel: {
          color: '#a99bb0',
          fontSize: compact ? 11 : 13,
          hideOverlap: true,
          formatter: compact ? shortDay : function (v) { return String(v); }
        }
      },
      yAxis: { type: 'value', axisLabel: { color: '#a99bb0' }, scale: !oneDay },
      series: series
    };
  }
  function renderCard(card, parent) {
    var el = document.createElement('article');
    el.className = 'graph-card';
    if (card.id) el.dataset.id = card.id;
    var h = document.createElement('h3');
    h.textContent = card.title || card.id;
    el.appendChild(h);
    if (card.description) {
      var desc = document.createElement('p');
      desc.className = 'graph-desc';
      desc.textContent = card.description;
      el.appendChild(desc);
    }
    appendLinks(el, card);
    if (card.status === 'not-a-chart' || card.status === 'empty') {
      appendNote(el, card.message || card.status);
      parent.appendChild(el);
      return;
    }
    if (card.status === 'live') {
      if (card.poll_href) {
        var pre = document.createElement('pre');
        pre.className = 'graph-note';
        pre.textContent = 'Loading…';
        el.appendChild(pre);
        fetch(card.poll_href, { credentials: 'same-origin' }).then(function (r) {
          return r.text();
        }).then(function (text) {
          pre.textContent = text.slice(0, 4000);
        }).catch(function () {
          pre.textContent = 'Live poll failed';
        });
      } else if (card.message) {
        appendNote(el, card.message);
      }
      parent.appendChild(el);
      return;
    }
    if (card.status === 'long-term' && hasSeriesPoints(card)) {
      if (typeof echarts === 'undefined') {
        appendNote(el, card.message || 'Charts unavailable');
        parent.appendChild(el);
        return;
      }
      var chart = document.createElement('div');
      chart.className = 'graph-chart';
      el.appendChild(chart);
      if (card.message) {
        var cap = document.createElement('p');
        cap.className = 'graph-note';
        cap.style.marginTop = '0.5rem';
        cap.style.flex = '0';
        cap.textContent = card.message;
        el.appendChild(cap);
      }
      parent.appendChild(el);
      chart.setAttribute('role', 'button');
      chart.tabIndex = 0;
      chart.setAttribute('aria-label', 'Open larger graph: ' + (card.title || card.id));
      chartCards.push({ mount: chart, card: card });
      var idx = chartCards.length - 1;
      chart.addEventListener('keydown', function (e) {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          openDetail(idx);
        }
      });
      return;
    }
    appendNote(el, card.message || 'No data yet');
    parent.appendChild(el);
  }
  function initCharts() {
    if (typeof echarts === 'undefined') return;
    chartCards.forEach(function (item, idx) {
      var instance = echarts.init(item.mount, 'dark');
      instance.setOption(chartOption(item.card, true));
      instance.resize();
      item.instance = instance;
      chartInstances.push(instance);
      instance.getZr().on('click', function () { openDetail(idx); });
    });
  }
  function openDetail(index) {
    if (!detailDialog || !detailMount || typeof echarts === 'undefined' || !chartCards.length) return;
    var n = chartCards.length;
    detailIndex = ((index % n) + n) % n;
    var card = chartCards[detailIndex].card;
    if (detailTitle) detailTitle.textContent = card.title || card.id;
    if (detailDesc) {
      if (card.description) {
        detailDesc.textContent = card.description;
        detailDesc.hidden = false;
      } else {
        detailDesc.textContent = '';
        detailDesc.hidden = true;
      }
    }
    if (!detailChart) detailChart = echarts.init(detailMount, 'dark');
    detailChart.setOption(chartOption(card, false), true);
    if (typeof detailDialog.showModal === 'function' && !detailDialog.open) detailDialog.showModal();
    requestAnimationFrame(function () { if (detailChart) detailChart.resize(); });
  }
  function loadGraphs() {
    if (catalog.dataset.loaded === '1') return;
    catalog.textContent = 'Loading…';
    fetch('` + HrefOpsGraphs + `', { credentials: 'same-origin' }).then(function (res) {
      return res.text().then(function (text) {
        if (!res.ok) throw new Error(res.status + ' ' + text);
        return JSON.parse(text);
      });
    }).then(function (payload) {
      catalog.textContent = '';
      catalog.dataset.loaded = '1';
      var byConcern = {};
      (payload.cards || []).forEach(function (card) {
        var key = card.concern || '';
        if (!byConcern[key]) byConcern[key] = [];
        byConcern[key].push(card);
      });
      concernOrder.forEach(function (pair) {
        var cards = byConcern[pair[0]];
        if (!cards || !cards.length) return;
        var section = document.createElement('section');
        section.className = 'graph-concern';
        var heading = document.createElement('h2');
        heading.textContent = pair[1];
        section.appendChild(heading);
        if (pair[2]) {
          var lead = document.createElement('p');
          lead.className = 'graph-concern-lead';
          lead.textContent = pair[2];
          section.appendChild(lead);
        }
        var grid = document.createElement('div');
        grid.className = 'graph-grid';
        cards.forEach(function (card) { renderCard(card, grid); });
        section.appendChild(grid);
        catalog.appendChild(section);
      });
      initCharts();
    }).catch(function (err) {
      catalog.textContent = String(err);
    });
  }
  window.addEventListener('resize', function () {
    chartInstances.forEach(function (inst) { inst.resize(); });
    if (detailChart && detailDialog && detailDialog.open) detailChart.resize();
  });
  var prevBtn = document.getElementById('graph-detail-prev');
  var nextBtn = document.getElementById('graph-detail-next');
  var closeBtn = document.getElementById('graph-detail-close');
  if (prevBtn) prevBtn.addEventListener('click', function () { openDetail(detailIndex - 1); });
  if (nextBtn) nextBtn.addEventListener('click', function () { openDetail(detailIndex + 1); });
  if (closeBtn) closeBtn.addEventListener('click', function () { if (detailDialog) detailDialog.close(); });
  if (detailDialog) {
    detailDialog.addEventListener('keydown', function (e) {
      if (e.key === 'ArrowLeft') { e.preventDefault(); openDetail(detailIndex - 1); }
      if (e.key === 'ArrowRight') { e.preventDefault(); openDetail(detailIndex + 1); }
    });
  }
  loadGraphs();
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

// PhoenixUIBase is the browser origin for Phoenix on this request's host (port 6006).
func PhoenixUIBase(r *http.Request) string {
	return landingHostPortURL(r, phoenixUIPort)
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
