package report

// pageHTML is the whole report: one file, zero external requests.
//
// No CDN, no web fonts, no charting library. The page has to open from a file://
// URL on a machine with no network, and a report that phones out to a CDN is
// neither private nor free. The charts are hand-drawn SVG from data embedded in
// the page.
//
// Colours come from a validated categorical palette (blue/orange/aqua/yellow/
// magenta), checked with the data-viz validator for colour-vision separation in
// both light and dark mode. Three light-mode slots fall below 3:1 against the
// surface, so identity is never carried by colour alone: every series has a
// legend entry, a direct label at the end of its line, and a row in the tables.
const pageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>nodetester — {{.ScenarioName}}</title>
<style>
  :root {
    color-scheme: light;
    --surface-1: #fcfcfb;
    --plane: #f9f9f7;
    --text-primary: #0b0b0b;
    --text-secondary: #52514e;
    --muted: #898781;
    --grid: #e1e0d9;
    --axis: #c3c2b7;
    --border: rgba(11,11,11,0.10);
    --good: #0ca30c;
    --critical: #d03b3b;
    --series-1: #2a78d6;
    --series-2: #eb6834;
    --series-3: #1baf7a;
    --series-4: #eda100;
    --series-5: #e87ba4;
  }
  @media (prefers-color-scheme: dark) {
    :root:where(:not([data-theme="light"])) {
      color-scheme: dark;
      --surface-1: #1a1a19;
      --plane: #0d0d0d;
      --text-primary: #ffffff;
      --text-secondary: #c3c2b7;
      --muted: #898781;
      --grid: #2c2c2a;
      --axis: #383835;
      --border: rgba(255,255,255,0.10);
      --good: #0ca30c;
      --critical: #d03b3b;
      --series-1: #3987e5;
      --series-2: #d95926;
      --series-3: #199e70;
      --series-4: #c98500;
      --series-5: #d55181;
    }
  }
  :root[data-theme="dark"] {
    color-scheme: dark;
    --surface-1: #1a1a19;
    --plane: #0d0d0d;
    --text-primary: #ffffff;
    --text-secondary: #c3c2b7;
    --muted: #898781;
    --grid: #2c2c2a;
    --axis: #383835;
    --border: rgba(255,255,255,0.10);
    --series-1: #3987e5;
    --series-2: #d95926;
    --series-3: #199e70;
    --series-4: #c98500;
    --series-5: #d55181;
  }

  * { box-sizing: border-box; }
  body {
    margin: 0;
    padding: 32px 24px 64px;
    background: var(--plane);
    color: var(--text-primary);
    font: 15px/1.55 system-ui, -apple-system, "Segoe UI", sans-serif;
  }
  .wrap { max-width: 1080px; margin: 0 auto; }
  h1 { font-size: 22px; margin: 0 0 4px; letter-spacing: -0.01em; }
  h2 { font-size: 15px; margin: 36px 0 12px; color: var(--text-secondary); font-weight: 600; }
  .sub { color: var(--muted); font-size: 13px; margin-bottom: 28px; }

  .tiles { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 12px; }
  .tile {
    background: var(--surface-1); border: 1px solid var(--border);
    border-radius: 10px; padding: 14px 16px;
  }
  .tile .label { font-size: 12px; color: var(--muted); text-transform: uppercase; letter-spacing: 0.04em; }
  .tile .value { font-size: 26px; font-weight: 600; margin-top: 2px; letter-spacing: -0.02em; }
  .tile .value.pass { color: var(--good); }
  .tile .value.fail { color: var(--critical); }

  .card {
    background: var(--surface-1); border: 1px solid var(--border);
    border-radius: 10px; padding: 8px 4px 4px;
  }
  .scroll { overflow-x: auto; }

  table { border-collapse: collapse; width: 100%; font-size: 14px; }
  th {
    text-align: left; font-size: 11px; text-transform: uppercase; letter-spacing: 0.05em;
    color: var(--muted); font-weight: 600; padding: 8px 12px; border-bottom: 1px solid var(--border);
    white-space: nowrap;
  }
  td { padding: 8px 12px; border-bottom: 1px solid var(--grid); vertical-align: top; }
  tr:last-child td { border-bottom: none; }
  td.num { font-variant-numeric: tabular-nums; }
  td.t { font-variant-numeric: tabular-nums; color: var(--muted); white-space: nowrap; }
  code { font: 12.5px/1.4 ui-monospace, SFMono-Regular, Menlo, monospace; color: var(--text-secondary); }

  .pill { display: inline-flex; align-items: center; gap: 5px; font-size: 12.5px; font-weight: 600; white-space: nowrap; }
  .pill.pass { color: var(--good); }
  .pill.fail { color: var(--critical); }
  .pill.skip { color: var(--muted); }

  .legend { display: flex; flex-wrap: wrap; gap: 14px; padding: 6px 14px 12px; }
  .legend span { display: inline-flex; align-items: center; gap: 6px; font-size: 13px; color: var(--text-secondary); }
  .swatch { width: 11px; height: 11px; border-radius: 3px; flex: none; }

  .chart-title {
    font-size: 12px; font-weight: 600; color: var(--text-secondary);
    padding: 10px 16px 0; letter-spacing: 0.01em;
  }
  .chart { width: 100%; height: 230px; display: block; }
  .chart text { font: 11px system-ui, sans-serif; fill: var(--muted); }
  .chart .grid { stroke: var(--grid); stroke-width: 1; }
  .chart .axis { stroke: var(--axis); stroke-width: 1; }
  .chart .line { fill: none; stroke-width: 2; stroke-linejoin: round; stroke-linecap: round; }
  .chart .evt { stroke: var(--muted); stroke-width: 1; stroke-dasharray: 3 3; }
  .chart .evt.failed { stroke: var(--critical); }
  .chart .dlabel { font-size: 11px; font-weight: 600; }
  .crosshair { stroke: var(--axis); stroke-width: 1; }
  .tip {
    position: fixed; pointer-events: none; opacity: 0; transition: opacity .08s;
    background: var(--surface-1); border: 1px solid var(--border); border-radius: 8px;
    padding: 8px 10px; font-size: 12.5px; box-shadow: 0 4px 14px rgba(0,0,0,.18); z-index: 10;
    white-space: nowrap;
  }
  .tip .row { display: flex; align-items: center; gap: 6px; }
  .tip .row .v { margin-left: auto; font-variant-numeric: tabular-nums; font-weight: 600; }
  .empty { color: var(--muted); font-size: 13.5px; padding: 10px 14px; }
  .note { color: var(--muted); font-size: 12.5px; margin: 6px 2px 0; }
</style>
</head>
<body>
<div class="wrap">
  <h1>{{.ScenarioName}}</h1>
  <div class="sub">
    nodetester &middot; {{.GeneratedAt.Format "2006-01-02 15:04:05 MST"}}
    {{if .Duration}} &middot; ran for {{.DurationText}}{{end}}
  </div>

  <div class="tiles">
    <div class="tile">
      <div class="label">Assertions</div>
      <div class="value {{if .AllPassed}}pass{{else}}fail{{end}}">{{.PassedAssertions}}/{{.TotalAssertions}}</div>
    </div>
    <div class="tile">
      <div class="label">Chaos events</div>
      <div class="value">{{len .Events}}</div>
    </div>
    <div class="tile">
      <div class="label">Failed events</div>
      <div class="value {{if .FailedEvents}}fail{{end}}">{{.FailedEvents}}</div>
    </div>
    <div class="tile">
      <div class="label">Nodes</div>
      <div class="value">{{len .Nodes}}</div>
    </div>
  </div>

  {{if .HasStats}}
  <h2>Resource usage</h2>
  <div class="card">
    <div class="legend" id="legend"></div>
    <div class="chart-title">CPU &mdash; percent of one core</div>
    <svg class="chart" id="cpu" preserveAspectRatio="none"></svg>
    <div class="chart-title">Memory &mdash; MB resident</div>
    <svg class="chart" id="mem" preserveAspectRatio="none"></svg>
  </div>
  <p class="note">Dashed vertical lines mark chaos events; red ones failed. Hover for values.</p>
  {{end}}

  <h2>Nodes</h2>
  <div class="card scroll">
    <table>
      <thead><tr><th>Node</th><th>Container</th><th>State</th><th>Restarts</th></tr></thead>
      <tbody>
      {{range .Nodes}}
        <tr>
          <td>{{.Name}}</td>
          <td><code>{{.ContainerID}}</code></td>
          <td>{{.State}}</td>
          <td class="num">{{.RestartCount}}</td>
        </tr>
      {{end}}
      </tbody>
    </table>
  </div>

  <h2>Timeline</h2>
  <div class="card scroll">
    {{if .Timeline}}
    <table>
      <thead><tr><th>Time</th><th>Kind</th><th>Action</th><th>Target</th><th>Result</th><th>Detail</th></tr></thead>
      <tbody>
      {{range .Timeline}}
        <tr>
          <td class="t">{{.At}}</td>
          <td>{{.Kind}}</td>
          <td><code>{{.Action}}</code></td>
          <td><code>{{.Target}}</code></td>
          <td>
            {{if eq .Status "pass"}}<span class="pill pass">&#10003; pass</span>
            {{else if eq .Status "fail"}}<span class="pill fail">&#10007; fail</span>
            {{else}}<span class="pill skip">&minus; skip</span>{{end}}
          </td>
          <td>{{.Detail}}</td>
        </tr>
      {{end}}
      </tbody>
    </table>
    {{else}}
    <p class="empty">No events or assertions in this scenario.</p>
    {{end}}
  </div>
</div>

<div class="tip" id="tip"></div>

<script>
const SERIES = {{.Series}};
const MARKERS = {{.Markers}};
const COLORS = ["--series-1","--series-2","--series-3","--series-4","--series-5"];

function cssVar(n){ return getComputedStyle(document.documentElement).getPropertyValue(n).trim(); }
function el(tag, attrs, text){
  const e = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const k in attrs) e.setAttribute(k, attrs[k]);
  if (text !== undefined) e.textContent = text;
  return e;
}
// Round the axis top up to a 1/2/5 x 10^n step so the four gridlines land on
// readable numbers rather than 38 / 75 / 113.
function niceMax(v){
  if (v <= 0) return 1;
  const mag = Math.pow(10, Math.floor(Math.log10(v)));
  const norm = v / mag;
  const step = norm <= 1 ? 1 : norm <= 2 ? 2 : norm <= 4 ? 4 : norm <= 5 ? 5 : 10;
  return step * mag;
}

function draw(svgId, key, unit, fmt){
  const svg = document.getElementById(svgId);
  if (!svg || !SERIES.length) return;
  svg.innerHTML = "";

  const W = svg.clientWidth || 900, H = 230;
  // Right padding leaves room for the direct labels; identity must not rely on
  // colour alone (three light-mode slots are below 3:1 against the surface).
  const pad = { l: 52, r: 84, t: 16, b: 26 };
  svg.setAttribute("viewBox", "0 0 " + W + " " + H);

  let tMax = 0, vMax = 0;
  for (const s of SERIES) {
    for (const t of s.times) tMax = Math.max(tMax, t);
    for (const v of s[key]) vMax = Math.max(vMax, v);
  }
  tMax = Math.max(tMax, 1);
  vMax = niceMax(vMax);

  const x = t => pad.l + (t / tMax) * (W - pad.l - pad.r);
  const y = v => H - pad.b - (v / vMax) * (H - pad.t - pad.b);

  // Recessive grid + value axis.
  for (let i = 0; i <= 4; i++) {
    const v = vMax * i / 4;
    svg.appendChild(el("line", { class: "grid", x1: pad.l, x2: W - pad.r, y1: y(v), y2: y(v) }));
    svg.appendChild(el("text", { x: pad.l - 8, y: y(v) + 4, "text-anchor": "end" }, fmt(v)));
  }
  svg.appendChild(el("line", { class: "axis", x1: pad.l, x2: W - pad.r, y1: y(0), y2: y(0) }));
  for (let i = 0; i <= 4; i++) {
    const t = tMax * i / 4;
    svg.appendChild(el("text", { x: x(t), y: H - 8, "text-anchor": "middle" },
      Math.floor(t / 60) + ":" + String(Math.round(t % 60)).padStart(2, "0")));
  }

  // Chaos events, so a spike can be attributed to the action that caused it.
  for (const m of MARKERS) {
    if (m.at < 0 || m.at > tMax) continue;
    svg.appendChild(el("line", {
      class: "evt" + (m.failed ? " failed" : ""),
      x1: x(m.at), x2: x(m.at), y1: pad.t, y2: y(0),
    }));
  }

  const labels = [];
  SERIES.forEach((s, i) => {
    const color = cssVar(COLORS[i % COLORS.length]);
    let d = "";
    for (let j = 0; j < s.times.length; j++) {
      d += (j ? " L " : "M ") + x(s.times[j]).toFixed(1) + " " + y(s[key][j]).toFixed(1);
    }
    svg.appendChild(el("path", { class: "line", d: d, stroke: color }));

    if (s.times.length) {
      const last = s.times.length - 1;
      labels.push({ y: y(s[key][last]), x: x(s.times[last]) + 8, text: s.node, color: color });
    }
  });

  // Direct labels are the relief the light-mode contrast WARN requires, so they
  // have to stay legible: series that end at the same value (every stopped node
  // sits at 0) would otherwise print on top of each other. Push them apart.
  const LINE_H = 13;
  labels.sort((a, b) => a.y - b.y);
  for (let i = 1; i < labels.length; i++) {
    if (labels[i].y - labels[i - 1].y < LINE_H) labels[i].y = labels[i - 1].y + LINE_H;
  }
  const overflow = labels.length ? labels[labels.length - 1].y - (H - pad.b) : 0;
  if (overflow > 0) for (const l of labels) l.y -= overflow;

  for (const l of labels) {
    svg.appendChild(el("text", { class: "dlabel", x: l.x, y: l.y + 4, fill: l.color }, l.text));
  }

  attachHover(svg, key, unit, fmt, x, y, tMax, pad, W, H);
}

function attachHover(svg, key, unit, fmt, x, y, tMax, pad, W, H) {
  const tip = document.getElementById("tip");
  const cross = el("line", { class: "crosshair", y1: pad.t, y2: H - pad.b, opacity: 0 });
  svg.appendChild(cross);

  svg.addEventListener("pointerleave", () => { tip.style.opacity = 0; cross.setAttribute("opacity", 0); });
  svg.addEventListener("pointermove", ev => {
    const box = svg.getBoundingClientRect();
    const px = (ev.clientX - box.left) * (W / box.width);
    if (px < pad.l || px > W - pad.r) { tip.style.opacity = 0; cross.setAttribute("opacity", 0); return; }

    const t = (px - pad.l) / (W - pad.l - pad.r) * tMax;
    cross.setAttribute("x1", px); cross.setAttribute("x2", px); cross.setAttribute("opacity", 1);

    let html = "<div style='color:var(--muted);margin-bottom:4px'>t = " +
      Math.floor(t / 60) + ":" + String(Math.round(t % 60)).padStart(2, "0") + "</div>";
    SERIES.forEach((s, i) => {
      if (!s.times.length) return;
      let best = 0;
      for (let j = 1; j < s.times.length; j++) {
        if (Math.abs(s.times[j] - t) < Math.abs(s.times[best] - t)) best = j;
      }
      html += "<div class='row'><span class='swatch' style='background:" +
        cssVar(COLORS[i % COLORS.length]) + "'></span>" + s.node +
        "<span class='v'>" + fmt(s[key][best]) + unit + "</span></div>";
    });
    tip.innerHTML = html;
    tip.style.opacity = 1;
    tip.style.left = Math.min(ev.clientX + 14, window.innerWidth - tip.offsetWidth - 12) + "px";
    tip.style.top = (ev.clientY + 14) + "px";
  });
}

function buildLegend(){
  const box = document.getElementById("legend");
  if (!box) return;
  box.innerHTML = "";
  SERIES.forEach((s, i) => {
    const span = document.createElement("span");
    const sw = document.createElement("span");
    sw.className = "swatch";
    sw.style.background = cssVar(COLORS[i % COLORS.length]);
    span.appendChild(sw);
    span.appendChild(document.createTextNode(s.node));
    box.appendChild(span);
  });
}

function renderAll(){
  buildLegend();
  // Zero prints as "0", not "0.0" — mixing "0.0" with "25" on one axis looks
  // like a bug even though it is only formatting.
  const fmt = v => v === 0 ? "0" : v.toFixed(v < 10 ? 1 : 0);
  draw("cpu", "cpu", "%", fmt);
  draw("mem", "memory", " MB", fmt);
}

renderAll();
addEventListener("resize", renderAll);
matchMedia("(prefers-color-scheme: dark)").addEventListener("change", renderAll);
</script>
</body>
</html>
`
