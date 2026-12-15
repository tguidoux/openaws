// OpenCloudWatch dashboard view and editor. The dashboard is the CloudWatch
// DashboardBody (24-column grid of widgets); widgets are evaluated by
// POST /api/widgets/data (or GET /shared/<token>/widgets/<i> for read-only
// share links). Range and variables live in the URL so a view can be shared.
// The Refresh control reloads the widgets in place (window.openawsRefresh).
(function () {
'use strict';
function start() {
const root = document.getElementById('cwd');
if (!root || root.dataset.ready) return;
root.dataset.ready = '1';
const NS = 'http://www.w3.org/2000/svg';
const COLS = 24;
const PALETTE = ['#1f77b4', '#ff7f0e', '#2ca02c', '#d62728', '#9467bd', '#8c564b', '#e377c2', '#7f7f7f', '#bcbd22', '#17becf',
    '#aec7e8', '#ffbb78', '#98df8a', '#ff9896', '#c5b0d5'];
const VIEWS = {timeSeries: 'Time series', singleValue: 'Single value', gauge: 'Gauge', bar: 'Bar / top list', pie: 'Pie', table: 'Table', heatmap: 'Heatmap (distribution)'};
const STATS = ['Average', 'Sum', 'Minimum', 'Maximum', 'SampleCount', 'p50', 'p90', 'p95', 'p99', 'p99.9', 'tm90', 'IQM'];
const info = JSON.parse(root.dataset.info || '{}');
const shared = !!info.share;
const $ = (sel, el) => (el || root).querySelector(sel);
const $$ = (sel, el) => Array.from((el || root).querySelectorAll(sel));
const path = p => (typeof uiPath === 'function' ? uiPath(p) : p);

let original = root.dataset.body || '{"widgets":[]}';
let body;
try { body = JSON.parse(original); } catch (e) { body = {widgets: []}; showError('The dashboard body is not valid JSON: ' + e.message); }
if (!Array.isArray(body.widgets)) body.widgets = [];
let editing = false;
let dirty = false;
const widgetState = new Map(); // element -> {data, widget}

// ---------- URL state: range and variables ----------
const params = new URLSearchParams(location.search);
const range = {start: params.get('start') || info.fixedStart || body.start || '-PT3H', end: params.get('end') || info.fixedEnd || body.end || ''};
const varValues = {};
params.forEach((v, k) => { if (k.startsWith('var.')) varValues[k.slice(4)] = v; });
function syncURL() {
    if (shared && info.fixedStart) return;
    const p = new URLSearchParams(location.search);
    p.set('start', range.start);
    if (range.end) p.set('end', range.end); else p.delete('end');
    Array.from(p.keys()).filter(k => k.startsWith('var.')).forEach(k => p.delete(k));
    Object.keys(varValues).forEach(k => { if (varValues[k] !== '') p.set('var.' + k, varValues[k]); });
    if (!editing) p.delete('edit');
    history.replaceState(null, '', location.pathname + '?' + p);
}

// ---------- helpers ----------
function el(tag, attrs, parent, text) {
    const n = document.createElement(tag);
    if (attrs) for (const k in attrs) {
        if (k === 'class') n.className = attrs[k];
        else if (attrs[k] !== undefined && attrs[k] !== null && attrs[k] !== false) n.setAttribute(k, attrs[k]);
    }
    if (text !== undefined) n.textContent = text;
    if (parent) parent.appendChild(n);
    return n;
}
function svg(tag, attrs, parent) {
    const n = document.createElementNS(NS, tag);
    for (const k in attrs) n.setAttribute(k, attrs[k]);
    if (parent) parent.appendChild(n);
    return n;
}
function fmt(v) {
    if (v === null || v === undefined || Number.isNaN(v)) return '–';
    const a = Math.abs(v);
    if (a >= 1e12) return (v / 1e12).toFixed(2).replace(/\.?0+$/, '') + 'T';
    if (a >= 1e9) return (v / 1e9).toFixed(2).replace(/\.?0+$/, '') + 'G';
    if (a >= 1e6) return (v / 1e6).toFixed(2).replace(/\.?0+$/, '') + 'M';
    if (a >= 1e4) return (v / 1e3).toFixed(1).replace(/\.?0+$/, '') + 'k';
    if (a !== 0 && a < 1e-3) return v.toExponential(2);
    return String(Math.round(v * 1000) / 1000);
}
function showError(msg) {
    const box = $('[data-cwd-error]');
    if (!box) return;
    box.textContent = msg || '';
    box.hidden = !msg;
}
function setDirty(d) {
    dirty = d;
    const m = $('[data-cwd-dirty]');
    if (m) m.hidden = !d;
}
function clone(o) { return JSON.parse(JSON.stringify(o)); }
function widgetTitle(w) {
    const p = w.properties || {};
    if (p.title) return p.title;
    if (w.type === 'text') return '';
    if (w.type === 'alarm') return 'Alarm status';
    if (w.type === 'explorer') return 'Explorer';
    return 'Untitled';
}
function debounce(fn, ms) { let t; return function () { clearTimeout(t); const a = arguments; t = setTimeout(() => fn.apply(null, a), ms); }; }

// ---------- layout ----------
// place computes grid positions: widgets with x/y keep them; others flow
// left to right, top to bottom, like the CloudWatch console.
function place(widgets) {
    const occupied = [];
    const fits = (x, y, w, h) => {
        if (x + w > COLS) return false;
        for (let r = y; r < y + h; r++) for (let c = x; c < x + w; c++) if (occupied[r] && occupied[r][c]) return false;
        return true;
    };
    const mark = (x, y, w, h) => { for (let r = y; r < y + h; r++) { occupied[r] = occupied[r] || []; for (let c = x; c < x + w; c++) occupied[r][c] = true; } };
    const out = widgets.map(w => ({w: Math.min(COLS, Math.max(1, w.width || 6)), h: Math.max(1, w.height || 6)}));
    widgets.forEach((w, i) => { if (Number.isInteger(w.x) && Number.isInteger(w.y)) { out[i].x = Math.min(w.x, COLS - out[i].w); out[i].y = w.y; mark(out[i].x, out[i].y, out[i].w, out[i].h); } });
    widgets.forEach((w, i) => {
        if (out[i].x !== undefined) return;
        for (let y = 0; ; y++) {
            for (let x = 0; x + out[i].w <= COLS; x++) if (fits(x, y, out[i].w, out[i].h)) { out[i].x = x; out[i].y = y; mark(x, y, out[i].w, out[i].h); return; }
        }
    });
    return out;
}

function renderGrid() {
    const grid = $('[data-cwd-grid]');
    grid.innerHTML = '';
    widgetState.clear();
    const pos = place(body.widgets);
    $('[data-cwd-empty]').hidden = body.widgets.length > 0;
    body.widgets.forEach((w, i) => {
        const card = el('section', {class: 'cwd-widget', 'data-type': w.type, 'data-index': i, 'aria-label': widgetTitle(w) || w.type}, grid);
        card.style.gridColumn = (pos[i].x + 1) + ' / span ' + pos[i].w;
        card.style.gridRow = (pos[i].y + 1) + ' / span ' + pos[i].h;
        const head = el('div', {class: 'cwd-widget-head'}, card);
        el('div', {class: 'cwd-widget-title', title: widgetTitle(w)}, head, widgetTitle(w));
        if (!shared) {
            const tools = el('div', {class: 'cwd-widget-tools'}, head);
            [['edit', 'Edit'], ['clone', 'Clone'], ['delete', 'Remove']].forEach(([a, t]) => {
                el('button', {type: 'button', class: 'btn btn-sm ' + (a === 'delete' ? 'btn-danger' : 'btn-secondary'), 'data-widget-action': a, 'aria-label': t + ' widget ' + (widgetTitle(w) || i + 1)}, tools, t);
            });
        }
        el('div', {class: 'cwd-body'}, card);
        if (!shared) el('div', {class: 'cwd-resize', 'aria-hidden': 'true', title: 'Drag to resize'}, card);
        loadWidget(card, w, i);
    });
    root.classList.toggle('cwd-editing', editing);
}

// ---------- data ----------
const queue = [];
let running = 0;
function limited(fn) {
    return new Promise((resolve, reject) => {
        queue.push(() => fn().then(resolve, reject).finally(() => { running--; next(); }));
        next();
    });
}
function next() { while (running < 6 && queue.length) { running++; queue.shift()(); } }

function fetchWidget(w, index) {
    if (shared) {
        const q = new URLSearchParams();
        if (!info.fixedStart) { q.set('start', range.start); if (range.end) q.set('end', range.end); }
        Object.keys(varValues).forEach(k => q.set('var.' + k, varValues[k]));
        return fetch(path('/shared/' + encodeURIComponent(info.share) + '/widgets/' + index + '?' + q), {cache: 'no-store'}).then(parse);
    }
    const req = {widget: w, variables: body.variables || [], values: varValues, start: range.start, end: range.end, periodOverride: body.periodOverride || ''};
    return fetch(path('/api/widgets/data?account=' + encodeURIComponent(info.account)), {
        method: 'POST', headers: {'Content-Type': 'application/json', 'X-OpenAWS-Partial': '1'}, credentials: 'same-origin', body: JSON.stringify(req),
    }).then(parse);
}
function parse(r) {
    if (r.ok) return r.json();
    return r.text().then(t => Promise.reject(r.status === 401 ? {status: 401, toString: () => 'Session expired'} : new Error(t.trim() || ('HTTP ' + r.status))));
}

function loadWidget(card, w, index, silent) {
    const target = $('.cwd-body', card);
    if (w.type === 'text') { renderMarkdown(target, (w.properties || {}).markdown || ''); return Promise.resolve(); }
    if (!silent) { target.setAttribute('aria-busy', 'true'); }
    return limited(() => fetchWidget(w, index)).then(data => {
        widgetState.set(card, {data: data, widget: w});
        draw(target, w, data);
    }).catch(err => {
        target.innerHTML = '';
        el('p', {class: 'cwd-msg cwd-err', role: 'alert'}, target, String(err && err.message || err));
        if (err && err.status === 401) throw err;
    }).finally(() => target.removeAttribute('aria-busy'));
}

function reloadAll(silent) {
    const cards = $$('.cwd-widget', $('[data-cwd-grid]'));
    return Promise.all(cards.map(c => loadWidget(c, body.widgets[+c.dataset.index], +c.dataset.index, silent)));
}

// ---------- rendering ----------
function draw(target, w, data) {
    target.innerHTML = '';
    const p = w.properties || {};
    if (w.type === 'alarm') return drawAlarms(target, data);
    if (w.type === 'explorer') return drawExplorer(target, data, p);
    if (data.messages && data.messages.length) el('p', {class: 'cwd-msg'}, target, data.messages.join(' '));
    const series = (data.series || []).map((s, i) => Object.assign({color: s.color || PALETTE[i % PALETTE.length]}, s));
    const view = p.view || 'timeSeries';
    if (view === 'heatmap') return drawHeatmap(target, data, p);
    if (!series.length || series.every(s => !s.values.length)) {
        el('p', {class: 'cwd-msg'}, target, 'No data in this range.');
        return;
    }
    switch (view) {
    case 'singleValue': return drawSingle(target, series, p, data);
    case 'gauge': return drawGauge(target, series, p, data);
    case 'bar': return drawBar(target, series, p);
    case 'pie': return drawPie(target, series, p);
    case 'table': return drawTable(target, series);
    }
    drawTimeSeries(target, series, p, data);
}

function last(s) { return s.values.length ? s.values[s.values.length - 1] : null; }
function reduceSeries(s, how) {
    if (!s.values.length) return null;
    switch (how) {
    case 'sum': return s.values.reduce((a, b) => a + b, 0);
    case 'avg': return s.values.reduce((a, b) => a + b, 0) / s.values.length;
    case 'max': return Math.max.apply(null, s.values);
    case 'min': return Math.min.apply(null, s.values);
    }
    return last(s);
}
function seriesValue(s, p) { return reduceSeries(s, p.setPeriodToTimeRange ? 'last' : (p.reduce || 'last')); }

function legend(target, series, p) {
    if (p.legend && p.legend.position === 'hidden') return;
    const lg = el('div', {class: 'cwd-legend'}, target);
    series.forEach(s => {
        const sp = el('span', {title: s.label}, lg);
        const i = el('i', null, sp); i.style.background = s.color;
        sp.appendChild(document.createTextNode(s.label));
        if (s.language && s.language !== 'metric') el('span', {class: 'cwd-lang'}, sp, s.language === 'promql' ? 'PromQL' : s.language === 'sql' ? 'SQL' : 'math');
    });
}

function horizontalAnnotations(p) {
    const out = [];
    ((p.annotations && p.annotations.horizontal) || []).forEach(a => {
        if (Array.isArray(a)) { a.forEach(b => b && typeof b.value === 'number' && out.push(b)); return; }
        if (a && typeof a.value === 'number') out.push(a);
    });
    return out;
}

function drawTimeSeries(target, series, p, data) {
    const box = el('div', {class: 'cwd-body'}, target);
    box.style.minHeight = '60px';
    legend(target, series, p);
    const w = box.clientWidth || 400, h = Math.max(60, box.clientHeight || 160);
    const pad = {l: 44, r: series.some(s => s.yAxis === 'right') ? 44 : 8, t: 6, b: 18};
    const root = svg('svg', {viewBox: `0 0 ${w} ${h}`, role: 'img', 'aria-label': 'Time series chart'}, box);
    const t0 = data.start, t1 = Math.max(data.end, t0 + 1);
    const x = t => pad.l + (t - t0) / (t1 - t0) * (w - pad.l - pad.r);
    const stacked = !!p.stacked;
    const thresholds = horizontalAnnotations(p);
    const alarmTh = (data.alarms || []).filter(a => typeof a.threshold === 'number');
    function scale(side) {
        const ss = series.filter(s => (s.yAxis === 'right') === (side === 'right'));
        if (!ss.length) return null;
        let lo = Infinity, hi = -Infinity;
        if (stacked) {
            const sums = {};
            ss.forEach(s => s.timestamps.forEach((t, i) => { sums[t] = (sums[t] || 0) + s.values[i]; }));
            Object.values(sums).forEach(v => { lo = Math.min(lo, v, 0); hi = Math.max(hi, v); });
        } else ss.forEach(s => s.values.forEach(v => { lo = Math.min(lo, v); hi = Math.max(hi, v); }));
        if (side === 'left') { thresholds.forEach(a => { lo = Math.min(lo, a.value); hi = Math.max(hi, a.value); }); alarmTh.forEach(a => { lo = Math.min(lo, a.threshold); hi = Math.max(hi, a.threshold); }); }
        const ax = (p.yAxis && p.yAxis[side]) || {};
        if (typeof ax.min === 'number') lo = ax.min;
        if (typeof ax.max === 'number') hi = ax.max;
        if (!(lo < hi)) { lo = (lo || 0) - 1; hi = (hi || 0) + 1; }
        if (lo > 0 && lo < hi * 0.5 && typeof ax.min !== 'number') lo = 0;
        return {lo: lo, hi: hi, y: v => h - pad.b - (v - lo) / (hi - lo) * (h - pad.t - pad.b)};
    }
    const left = scale('left') || scale('right'), right = scale('right');
    for (let i = 0; i <= 3; i++) {
        const v = left.lo + (left.hi - left.lo) * i / 3, yy = left.y(v);
        svg('line', {x1: pad.l, x2: w - pad.r, y1: yy, y2: yy, stroke: 'currentColor', 'stroke-opacity': 0.12}, root);
        svg('text', {x: pad.l - 4, y: yy + 3, 'text-anchor': 'end', 'font-size': 10, fill: 'currentColor', 'fill-opacity': 0.7}, root).textContent = fmt(v);
        if (right && series.some(s => s.yAxis === 'right')) {
            const rv = right.lo + (right.hi - right.lo) * i / 3;
            svg('text', {x: w - pad.r + 4, y: right.y(rv) + 3, 'font-size': 10, fill: 'currentColor', 'fill-opacity': 0.7}, root).textContent = fmt(rv);
        }
    }
    const ticks = Math.max(1, Math.min(6, Math.floor((w - pad.l - pad.r) / 90)));
    const short = (t1 - t0) < 86400 * 2;
    for (let i = 0; i <= ticks; i++) {
        const t = t0 + (t1 - t0) * i / ticks;
        svg('text', {x: x(t), y: h - 4, 'text-anchor': i === 0 ? 'start' : i === ticks ? 'end' : 'middle', 'font-size': 10, fill: 'currentColor', 'fill-opacity': 0.7}, root)
            .textContent = new Date(t * 1000).toLocaleString([], short ? {hour: '2-digit', minute: '2-digit'} : {month: 'short', day: 'numeric'});
    }
    const base = {};
    series.forEach(s => {
        const sc = s.yAxis === 'right' && right ? right : left;
        if (!s.timestamps.length) return;
        const pts = s.timestamps.map((t, i) => {
            const b = stacked ? (base[t] || 0) : 0;
            const v = s.values[i] + b;
            if (stacked) base[t] = v;
            return [x(t), sc.y(v), sc.y(b)];
        });
        const line = pts.map((q, i) => (i ? 'L' : 'M') + q[0].toFixed(1) + ',' + q[1].toFixed(1)).join('');
        if (stacked) {
            const back = pts.slice().reverse().map(q => 'L' + q[0].toFixed(1) + ',' + q[2].toFixed(1)).join('');
            svg('path', {d: line + back + 'Z', fill: s.color, 'fill-opacity': 0.35, stroke: 'none'}, root);
        }
        svg('path', {d: line, fill: 'none', stroke: s.color, 'stroke-width': 1.5}, root);
        if (pts.length === 1) svg('circle', {cx: pts[0][0], cy: pts[0][1], r: 2.5, fill: s.color}, root);
    });
    thresholds.forEach(a => {
        const yy = left.y(a.value);
        svg('line', {x1: pad.l, x2: w - pad.r, y1: yy, y2: yy, stroke: a.color || '#d62728', 'stroke-dasharray': '4 3'}, root);
        if (a.label) svg('text', {x: w - pad.r - 2, y: yy - 3, 'text-anchor': 'end', 'font-size': 10, fill: a.color || '#d62728'}, root).textContent = a.label;
    });
    alarmTh.forEach(a => {
        const yy = left.y(a.threshold);
        svg('line', {x1: pad.l, x2: w - pad.r, y1: yy, y2: yy, stroke: '#d62728', 'stroke-dasharray': '2 2', 'stroke-opacity': 0.8}, root);
        svg('text', {x: pad.l + 2, y: yy - 3, 'font-size': 10, fill: '#d62728'}, root).textContent = a.alarm + ' (' + a.state + ')';
    });
    ((p.annotations && p.annotations.vertical) || []).forEach(a => {
        const v = Array.isArray(a) ? a[0] : a;
        if (!v || !v.value) return;
        const t = Date.parse(v.value) / 1000;
        if (!(t >= t0 && t <= t1)) return;
        svg('line', {x1: x(t), x2: x(t), y1: pad.t, y2: h - pad.b, stroke: v.color || '#9467bd', 'stroke-dasharray': '4 3'}, root);
        if (v.label) svg('text', {x: x(t) + 3, y: pad.t + 10, 'font-size': 10, fill: v.color || '#9467bd'}, root).textContent = v.label;
    });
    (data.transitions || []).forEach(tr => {
        if (!(tr.t >= t0 && tr.t <= t1)) return;
        const c = tr.state === 'ALARM' ? '#d62728' : tr.state === 'OK' ? '#2ca02c' : '#ff7f0e';
        const m = svg('line', {x1: x(tr.t), x2: x(tr.t), y1: pad.t, y2: h - pad.b, stroke: c, 'stroke-width': 2, 'stroke-opacity': 0.7}, root);
        svg('title', {}, m).textContent = tr.alarm + ' → ' + tr.state + ' at ' + new Date(tr.t * 1000).toLocaleString();
    });
    // Hover: values at the nearest timestamp.
    const tip = svg('text', {x: pad.l + 4, y: pad.t + 10, 'font-size': 10, fill: 'currentColor'}, root);
    const cursor = svg('line', {y1: pad.t, y2: h - pad.b, stroke: 'currentColor', 'stroke-opacity': 0, 'pointer-events': 'none'}, root);
    const sel = svg('rect', {class: 'cwd-zoom', y: pad.t, height: h - pad.t - pad.b, width: 0, visibility: 'hidden'}, root);
    const toT = ev => { const r = root.getBoundingClientRect(); const px = (ev.clientX - r.left) * w / r.width; return t0 + (px - pad.l) / (w - pad.l - pad.r) * (t1 - t0); };
    let dragFrom = null;
    root.addEventListener('pointermove', ev => {
        const t = toT(ev);
        cursor.setAttribute('x1', x(t)); cursor.setAttribute('x2', x(t)); cursor.setAttribute('stroke-opacity', 0.3);
        const parts = series.map(s => {
            let best = -1, bd = Infinity;
            s.timestamps.forEach((ts, i) => { const d = Math.abs(ts - t); if (d < bd) { bd = d; best = i; } });
            return best >= 0 ? s.label + ': ' + fmt(s.values[best]) : null;
        }).filter(Boolean).slice(0, 4);
        tip.textContent = new Date(t * 1000).toLocaleTimeString([], {hour: '2-digit', minute: '2-digit'}) + '  ' + parts.join('  ');
        if (dragFrom !== null) { const a = Math.min(x(dragFrom), x(t)), b = Math.max(x(dragFrom), x(t)); sel.setAttribute('x', a); sel.setAttribute('width', b - a); sel.setAttribute('visibility', 'visible'); }
    });
    root.addEventListener('pointerleave', () => { tip.textContent = ''; cursor.setAttribute('stroke-opacity', 0); });
    if (!editing && !(shared && info.fixedStart)) {
        // Zoom: drag across the chart to set an absolute range.
        root.addEventListener('pointerdown', ev => { dragFrom = toT(ev); root.setPointerCapture(ev.pointerId); });
        root.addEventListener('pointerup', ev => {
            if (dragFrom === null) return;
            const a = Math.min(dragFrom, toT(ev)), b = Math.max(dragFrom, toT(ev));
            dragFrom = null; sel.setAttribute('visibility', 'hidden');
            if (b - a < (t1 - t0) / 100) return;
            setRange(new Date(a * 1000).toISOString(), new Date(b * 1000).toISOString());
        });
    }
}

function sparkline(target, s, color) {
    const box = el('div', {class: 'cwd-single-spark'}, target);
    const w = box.clientWidth || 120, h = 32;
    const r = svg('svg', {viewBox: `0 0 ${w} ${h}`, preserveAspectRatio: 'none', 'aria-hidden': 'true'}, box);
    if (s.values.length < 2) return;
    const lo = Math.min.apply(null, s.values), hi = Math.max.apply(null, s.values) || lo + 1;
    const t0 = s.timestamps[0], t1 = s.timestamps[s.timestamps.length - 1];
    const d = s.timestamps.map((t, i) => (i ? 'L' : 'M') + ((t - t0) / (t1 - t0 || 1) * w).toFixed(1) + ',' + (h - 2 - (s.values[i] - lo) / ((hi - lo) || 1) * (h - 4)).toFixed(1)).join('');
    svg('path', {d: d, fill: 'none', stroke: color, 'stroke-width': 1.5}, r);
}
function thresholdColor(v, p) {
    let c = null;
    horizontalAnnotations(p).forEach(a => { if (v >= a.value) c = a.color || '#d62728'; });
    return c;
}
function drawSingle(target, series, p) {
    const box = el('div', {class: 'cwd-single'}, target);
    series.forEach(s => {
        const it = el('div', {class: 'cwd-single-item'}, box);
        const v = seriesValue(s, p);
        const val = el('div', {class: 'cwd-single-value'}, it, fmt(v));
        const c = v !== null && thresholdColor(v, p);
        if (c) val.style.color = c;
        el('div', {class: 'cwd-single-label', title: s.label}, it, s.label);
        if (p.sparkline !== false && s.values.length > 1) sparkline(it, s, s.color);
    });
}
function drawGauge(target, series, p) {
    const box = el('div', {class: 'cwd-single'}, target);
    const ax = (p.yAxis && p.yAxis.left) || {};
    series.forEach(s => {
        const it = el('div', {class: 'cwd-single-item'}, box);
        const v = seriesValue(s, p);
        const lo = typeof ax.min === 'number' ? ax.min : 0, hi = typeof ax.max === 'number' ? ax.max : Math.max(100, v || 0);
        const f = Math.max(0, Math.min(1, ((v || 0) - lo) / ((hi - lo) || 1)));
        const r = svg('svg', {viewBox: '0 0 120 70', role: 'img', 'aria-label': s.label + ' ' + fmt(v)}, it);
        const arc = (a0, a1) => { const p0 = [60 - 50 * Math.cos(a0), 62 - 50 * Math.sin(a0)], p1 = [60 - 50 * Math.cos(a1), 62 - 50 * Math.sin(a1)]; return `M${p0[0]},${p0[1]} A50,50 0 0 1 ${p1[0]},${p1[1]}`; };
        svg('path', {d: arc(0, Math.PI), fill: 'none', stroke: 'currentColor', 'stroke-opacity': 0.15, 'stroke-width': 10}, r);
        svg('path', {d: arc(0, Math.max(0.001, f * Math.PI)), fill: 'none', stroke: thresholdColor(v, p) || s.color, 'stroke-width': 10}, r);
        svg('text', {x: 60, y: 58, 'text-anchor': 'middle', 'font-size': 16, 'font-weight': 600, fill: 'currentColor'}, r).textContent = fmt(v);
        el('div', {class: 'cwd-single-label', title: s.label}, it, s.label);
    });
}
function drawBar(target, series, p) {
    const rows = series.map(s => ({s: s, v: seriesValue(s, p)})).filter(r => r.v !== null).sort((a, b) => b.v - a.v);
    const box = el('div', {class: 'cwd-body'}, target);
    const w = box.clientWidth || 300, rh = 18, h = Math.max(rows.length * rh + 4, 40);
    const r = svg('svg', {viewBox: `0 0 ${w} ${h}`, role: 'img', 'aria-label': 'Bar chart'}, box);
    box.style.overflow = 'auto';
    const max = Math.max.apply(null, rows.map(x => Math.abs(x.v))) || 1;
    const labelW = Math.min(w * 0.4, 180);
    rows.forEach((row, i) => {
        const y = i * rh + 2;
        svg('text', {x: labelW - 4, y: y + 12, 'text-anchor': 'end', 'font-size': 10, fill: 'currentColor'}, r).textContent = row.s.label.length > 32 ? row.s.label.slice(0, 31) + '…' : row.s.label;
        const bw = Math.abs(row.v) / max * (w - labelW - 50);
        svg('rect', {x: labelW, y: y + 2, width: Math.max(1, bw), height: rh - 6, fill: row.s.color, rx: 2}, r);
        svg('text', {x: labelW + bw + 4, y: y + 12, 'font-size': 10, fill: 'currentColor'}, r).textContent = fmt(row.v);
    });
}
function drawPie(target, series, p) {
    const rows = series.map(s => ({s: s, v: Math.max(0, seriesValue(s, p) || 0)})).filter(r => r.v > 0);
    const total = rows.reduce((a, r) => a + r.v, 0);
    const box = el('div', {class: 'cwd-body'}, target);
    const r = svg('svg', {viewBox: '-1.1 -1.1 2.2 2.2', role: 'img', 'aria-label': 'Pie chart'}, box);
    let a = -Math.PI / 2;
    rows.forEach(row => {
        const da = row.v / total * Math.PI * 2;
        const large = da > Math.PI ? 1 : 0;
        const d = rows.length === 1 ? 'M0,-1 A1,1 0 1 1 -0.001,-1 Z' : `M0,0 L${Math.cos(a)},${Math.sin(a)} A1,1 0 ${large} 1 ${Math.cos(a + da)},${Math.sin(a + da)} Z`;
        const seg = svg('path', {d: d, fill: row.s.color}, r);
        svg('title', {}, seg).textContent = row.s.label + ': ' + fmt(row.v) + ' (' + Math.round(row.v / total * 100) + '%)';
        a += da;
    });
    legend(target, rows.map(x => x.s), p);
}
function drawTable(target, series) {
    const wrap = el('div', {class: 'table-wrap cwd-table'}, target);
    const t = el('table', {class: 'table table-compact'}, wrap);
    const hr = el('tr', null, el('thead', null, t));
    ['Series', 'Last', 'Min', 'Max', 'Avg', 'Sum'].forEach((h, i) => el('th', {scope: 'col', class: i ? 'num' : ''}, hr, h));
    const tb = el('tbody', null, t);
    series.forEach(s => {
        const tr = el('tr', null, tb);
        const td = el('td', {class: 'cell-wrap'}, tr); const i = el('i', null, td); i.style.cssText = 'display:inline-block;width:8px;height:8px;border-radius:2px;margin-right:6px;background:' + s.color; td.appendChild(document.createTextNode(s.label));
        ['last', 'min', 'max', 'avg', 'sum'].forEach(k => el('td', {class: 'num'}, tr, fmt(reduceSeries(s, k))));
    });
}
function drawHeatmap(target, data, p) {
    const cols = data.heatmap || [];
    if (!cols.length) { el('p', {class: 'cwd-msg'}, target, 'No distribution in this range (heatmaps read the percentile sketches of metric rows).'); return; }
    const box = el('div', {class: 'cwd-body'}, target);
    const w = box.clientWidth || 400, h = Math.max(60, box.clientHeight || 160), pad = {l: 44, b: 16, t: 4};
    const r = svg('svg', {viewBox: `0 0 ${w} ${h}`, role: 'img', 'aria-label': 'Heatmap of the value distribution'}, box);
    let lo = Infinity, hi = -Infinity;
    cols.forEach(c => c.deciles.forEach(v => { lo = Math.min(lo, v); hi = Math.max(hi, v); }));
    if (!(lo < hi)) { lo -= 1; hi += 1; }
    const y = v => h - pad.b - (v - lo) / (hi - lo) * (h - pad.b - pad.t);
    const cw = (w - pad.l) / cols.length;
    const maxCount = Math.max.apply(null, cols.map(c => c.count)) || 1;
    cols.forEach((c, i) => {
        for (let d = 0; d < 10; d++) {
            const y0 = y(c.deciles[d]), y1 = y(c.deciles[d + 1]);
            const height = Math.max(1, y0 - y1);
            // Each decile band holds 10% of the samples: narrower bands are denser.
            const density = Math.min(1, (c.count / maxCount) * 0.1 * (h - pad.b - pad.t) / height);
            const cell = svg('rect', {x: pad.l + i * cw, y: y1, width: Math.max(1, cw - 0.5), height: height, fill: '#ff7f0e', 'fill-opacity': (0.08 + 0.9 * density).toFixed(2)}, r);
            if (d === 9) svg('title', {}, cell).textContent = new Date(c.t * 1000).toLocaleString() + ' · ' + c.count + ' samples · p50 ' + fmt(c.deciles[5]) + ' · p90 ' + fmt(c.deciles[9]) + ' · max ' + fmt(c.deciles[10]);
        }
    });
    for (let i = 0; i <= 3; i++) {
        const v = lo + (hi - lo) * i / 3;
        svg('text', {x: pad.l - 4, y: y(v) + 3, 'text-anchor': 'end', 'font-size': 10, fill: 'currentColor', 'fill-opacity': 0.7}, r).textContent = fmt(v);
    }
    el('div', {class: 'cwd-heat-legend'}, target, 'Darker = more samples. Deciles from the stored percentile sketches.');
}
function drawAlarms(target, data) {
    const list = el('ul', {class: 'cwd-md'}, target);
    list.style.listStyle = 'none'; list.style.padding = '0';
    (data.alarms || []).forEach(a => {
        const li = el('li', null, list);
        const cls = a.state === 'ALARM' ? 'cwd-alarm' : a.state === 'OK' ? 'cwd-ok' : 'cwd-insufficient';
        el('strong', {class: cls}, li, (a.found ? a.state : 'NOT FOUND') + ' ');
        li.appendChild(document.createTextNode(a.name));
        if (a.reason) el('div', {class: 'hint'}, li, a.reason);
    });
    if (!(data.alarms || []).length) el('p', {class: 'cwd-msg'}, target, 'No alarm in this widget.');
}
function drawExplorer(target, data) {
    const graphs = data.graphs || [];
    if (!graphs.length) { el('p', {class: 'cwd-msg'}, target, 'No metric matches.'); return; }
    const box = el('div', {class: 'cwd-explorer'}, target);
    graphs.forEach((g, i) => {
        const cell = el('div', null, box);
        el('h3', {title: g.metric + ' ' + g.group}, cell, g.metric + (g.group ? ' · ' + g.group : ''));
        const s = Object.assign({color: PALETTE[i % PALETTE.length]}, g.series);
        if (!s.timestamps.length) { el('p', {class: 'cwd-msg'}, cell, 'No data'); return; }
        const t0 = s.timestamps[0], t1 = s.timestamps[s.timestamps.length - 1];
        drawTimeSeries(cell, [s], {legend: {position: 'hidden'}}, {start: t0, end: t1});
    });
}

// Minimal, safe markdown: headings, emphasis, code, links, lists, paragraphs.
function renderMarkdown(target, md) {
    target.innerHTML = '';
    const box = el('div', {class: 'cwd-md'}, target);
    let list = null;
    md.split(/\n/).forEach(line => {
        const h = /^(#{1,3})\s+(.*)$/.exec(line);
        const li = /^\s*(?:[-*]|\d+\.)\s+(.*)$/.exec(line);
        if (li) { if (!list) list = el('ul', null, box); inline(el('li', null, list), li[1]); return; }
        list = null;
        if (h) { inline(el('h' + h[1].length, null, box), h[2]); return; }
        if (line.trim()) inline(el('p', null, box), line);
    });
}
function inline(parent, text) {
    const re = /(\*\*[^*]+\*\*|\*[^*]+\*|`[^`]+`|\[[^\]]+\]\([^)\s]+\))/g;
    let i = 0, m;
    while ((m = re.exec(text))) {
        parent.appendChild(document.createTextNode(text.slice(i, m.index)));
        const t = m[0];
        if (t.startsWith('**')) el('strong', null, parent, t.slice(2, -2));
        else if (t.startsWith('`')) el('code', null, parent, t.slice(1, -1));
        else if (t.startsWith('*')) el('em', null, parent, t.slice(1, -1));
        else {
            const lm = /^\[([^\]]+)\]\(([^)\s]+)\)$/.exec(t);
            const href = lm[2];
            if (/^(https?:\/\/|\/|#)/.test(href)) el('a', {href: href, rel: 'noopener noreferrer', target: /^https?:/.test(href) ? '_blank' : null}, parent, lm[1]);
            else parent.appendChild(document.createTextNode(lm[1]));
        }
        i = m.index + t.length;
    }
    parent.appendChild(document.createTextNode(text.slice(i)));
}

// ---------- range and variables toolbar ----------
const rangeSel = $('[data-cwd-range]');
function syncRangeUI() {
    const known = !range.end && Array.from(rangeSel.options).some(o => o.value === range.start);
    rangeSel.value = known ? range.start : 'custom';
    $('[data-cwd-custom]').hidden = known;
    if (!known) {
        const toLocal = s => { const d = /^-P/.test(s) ? new Date() : new Date(s); return isNaN(d) ? '' : new Date(d - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16); };
        $('[data-cwd-from]').value = toLocal(range.start);
        $('[data-cwd-to]').value = range.end ? toLocal(range.end) : toLocal(new Date().toISOString());
    }
    rangeSel.disabled = shared && !!info.fixedStart;
}
function setRange(s, e) {
    range.start = s; range.end = e || '';
    syncRangeUI(); syncURL(); reloadAll();
}
rangeSel.addEventListener('change', () => {
    if (rangeSel.value === 'custom') { $('[data-cwd-custom]').hidden = false; return; }
    setRange(rangeSel.value, '');
});
$('[data-cwd-apply-range]').addEventListener('click', () => {
    const f = new Date($('[data-cwd-from]').value), t = new Date($('[data-cwd-to]').value);
    if (isNaN(f) || isNaN(t) || t <= f) { showError('Choose a start before the end.'); return; }
    showError(''); setRange(f.toISOString(), t.toISOString());
});

const dimCache = {};
function dimensionValues(name) {
    if (!dimCache[name]) dimCache[name] = fetch(path('/api/catalog/dimensions?account=' + encodeURIComponent(info.account))).then(r => r.ok ? r.json() : {}).catch(() => ({}));
    return dimCache[name].then(all => all[name] || []);
}
function renderVariables() {
    const box = $('[data-cwd-vars]');
    box.innerHTML = '';
    (body.variables || []).forEach(v => {
        if (v.visible === false) return;
        const lab = el('label', {class: 'cwd-field'}, box, (v.label || v.id) + ' ');
        const current = varValues[v.id] !== undefined ? varValues[v.id] : (v.defaultValue || '');
        const commit = val => { varValues[v.id] = val; syncURL(); reloadAll(); };
        const values = (v.values || []).map(x => x.value);
        const makeSelect = opts => {
            const s = el('select', {'aria-label': v.label || v.id}, lab);
            if (!opts.includes(current)) opts.unshift(current);
            opts.forEach(o => el('option', {value: o}, s, o === '' ? '(default)' : o));
            s.value = current;
            s.addEventListener('change', () => commit(s.value));
        };
        if (values.length) makeSelect(values);
        else if (v.type === 'property' && v.property !== 'region' && !shared) dimensionValues(v.property).then(makeSelect);
        else {
            const i = el('input', {type: 'text', value: current, 'aria-label': v.label || v.id, size: 14}, lab);
            i.addEventListener('change', () => commit(i.value));
        }
    });
}

// ---------- editing: drag, resize, widget actions ----------
function setEditing(on) {
    editing = on;
    root.classList.toggle('cwd-editing', on);
    $$('[data-cwd-edit-only]').forEach(b => { b.hidden = !on; });
    const eb = $('[data-cwd-action="edit"]'); if (eb) eb.hidden = on || !info.canEdit;
    const vb = $('[data-cwd-action="variables"]'); if (vb) vb.hidden = !on;
    syncURL();
}
function gridMetrics() {
    const g = $('[data-cwd-grid]');
    const r = g.getBoundingClientRect();
    const gap = parseFloat(getComputedStyle(g).columnGap) || 8;
    const row = parseFloat(getComputedStyle(root).getPropertyValue('--cwd-row')) || 40;
    return {left: r.left, top: r.top, col: (r.width + gap) / COLS, row: row + gap};
}
function pinPositions() {
    const pos = place(body.widgets);
    body.widgets.forEach((w, i) => { w.x = pos[i].x; w.y = pos[i].y; w.width = pos[i].w; w.height = pos[i].h; });
}
root.addEventListener('pointerdown', ev => {
    if (!editing) return;
    const card = ev.target.closest('.cwd-widget');
    if (!card) return;
    const resize = ev.target.closest('.cwd-resize');
    if (!resize && (!ev.target.closest('.cwd-widget-head') || ev.target.closest('button'))) return;
    ev.preventDefault();
    pinPositions();
    const i = +card.dataset.index, w = body.widgets[i], m = gridMetrics();
    const start = {x: ev.clientX, y: ev.clientY, wx: w.x, wy: w.y, ww: w.width, wh: w.height};
    card.classList.add('cwd-dragging');
    card.setPointerCapture(ev.pointerId);
    const move = e => {
        const dc = Math.round((e.clientX - start.x) / m.col), dr = Math.round((e.clientY - start.y) / m.row);
        if (resize) {
            w.width = Math.max(1, Math.min(COLS - w.x, start.ww + dc));
            w.height = Math.max(1, start.wh + dr);
        } else {
            w.x = Math.max(0, Math.min(COLS - w.width, start.wx + dc));
            w.y = Math.max(0, start.wy + dr);
        }
        card.style.gridColumn = (w.x + 1) + ' / span ' + w.width;
        card.style.gridRow = (w.y + 1) + ' / span ' + w.height;
    };
    const up = () => {
        card.removeEventListener('pointermove', move);
        card.removeEventListener('pointerup', up);
        card.classList.remove('cwd-dragging');
        if (w.x !== start.wx || w.y !== start.wy || w.width !== start.ww || w.height !== start.wh) { setDirty(true); renderGrid(); }
    };
    card.addEventListener('pointermove', move);
    card.addEventListener('pointerup', up);
});
root.addEventListener('click', ev => {
    const b = ev.target.closest('[data-widget-action]');
    if (!b) return;
    const i = +b.closest('.cwd-widget').dataset.index;
    switch (b.dataset.widgetAction) {
    case 'edit': openPanel(i); break;
    case 'clone': {
        pinPositions();
        const c = clone(body.widgets[i]); delete c.x; delete c.y;
        body.widgets.push(c); setDirty(true); renderGrid(); break;
    }
    case 'delete':
        window.openawsConfirm({ message: 'Remove widget "' + (widgetTitle(body.widgets[i]) || body.widgets[i].type) + '"?', confirmLabel: 'Remove', danger: true }).then(ok => {
            if (!ok) return;
            body.widgets.splice(i, 1); setDirty(true); renderGrid();
        });
        break;
    }
});

// ---------- dialogs ----------
function openDialog(name) { const d = $('[data-cwd-dialog="' + name + '"]'); if (d && !d.open) d.showModal(); return d; }
root.addEventListener('click', ev => { const c = ev.target.closest('[data-cwd-dialog-close]'); if (c) c.closest('dialog').close(); });

const WIDGETS = [
    {label: 'Time series', hint: 'Lines or stacked areas', make: () => metricWidget('timeSeries')},
    {label: 'Single value', hint: 'Latest value, sparkline, thresholds', make: () => Object.assign(metricWidget('singleValue'), {}), extra: {sparkline: true}},
    {label: 'Gauge', hint: 'Value against a min/max', make: () => metricWidget('gauge'), extra: {yAxis: {left: {min: 0, max: 100}}}},
    {label: 'Bar / top list', hint: 'One bar per series', make: () => metricWidget('bar')},
    {label: 'Pie', hint: 'Share of each series', make: () => metricWidget('pie')},
    {label: 'Table', hint: 'Last, min, max, avg, sum', make: () => metricWidget('table')},
    {label: 'Heatmap', hint: 'Distribution from percentile sketches', make: () => metricWidget('heatmap')},
    {label: 'Text', hint: 'Markdown', make: () => ({type: 'text', width: 12, height: 3, properties: {markdown: '## Title\nSome **markdown**.'}})},
    {label: 'Alarm status', hint: 'States of alarms', make: () => ({type: 'alarm', width: 8, height: 4, properties: {title: 'Alarms', alarms: []}})},
    {label: 'Explorer', hint: 'One graph per dimension value', make: () => ({type: 'explorer', width: 24, height: 8, properties: {metrics: [{metricName: '', resourceType: '', stat: 'Average'}], labels: [], splitBy: '', title: 'Explorer'}})},
];
function metricWidget(view) {
    return {type: 'metric', width: view === 'timeSeries' ? 12 : 6, height: 6,
        properties: {title: '', view: view, region: info.region || 'us-east-1', stat: 'Average', period: 300, metrics: []}};
}
function openPicker() {
    const box = $('[data-cwd-picker]');
    box.innerHTML = '';
    WIDGETS.forEach(w => {
        const b = el('button', {type: 'button'}, box, w.label);
        el('small', null, b, w.hint);
        b.addEventListener('click', () => {
            $('[data-cwd-dialog="picker"]').close();
            const wd = w.make();
            if (w.extra) Object.assign(wd.properties, w.extra);
            pinPositions();
            body.widgets.push(wd);
            setDirty(true);
            renderGrid();
            openPanel(body.widgets.length - 1, true);
        });
    });
    openDialog('picker');
}

// ---------- widget editor side panel ----------
let panel = null; // {index, draft, isNew}
const catalog = {};
function loadCatalog() {
    if (catalog.p) return catalog.p;
    const acct = encodeURIComponent(info.account);
    catalog.p = Promise.all([
        fetch(path('/api/catalog/namespaces?account=' + acct)).then(r => r.ok ? r.json() : []),
        fetch(path('/api/catalog/metrics?account=' + acct)).then(r => r.ok ? r.json() : []),
        fetch(path('/api/catalog/dimensions?account=' + acct)).then(r => r.ok ? r.json() : {}),
    ]).then(([ns, metrics, dims]) => { catalog.ns = ns; catalog.metrics = metrics; catalog.dims = dims; ensureDatalists(); }).catch(() => {});
    return catalog.p;
}
function ensureDatalists() {
    let host = $('[data-cwd-lists]');
    if (!host) host = el('div', {'data-cwd-lists': '', hidden: ''}, root);
    host.innerHTML = '';
    const list = (id, values) => { const d = el('datalist', {id: id}, host); values.forEach(v => el('option', {value: v}, d)); };
    list('cwd-ns', catalog.ns || []);
    list('cwd-metric', Array.from(new Set((catalog.metrics || []).map(m => m.metricName))));
    list('cwd-dimname', Object.keys(catalog.dims || {}));
    list('cwd-stat', STATS);
    Object.keys(catalog.dims || {}).forEach((k, i) => list('cwd-dimval-' + i, catalog.dims[k]));
}
function dimValueList(name) {
    const keys = Object.keys(catalog.dims || {});
    const i = keys.indexOf(name);
    return i >= 0 ? 'cwd-dimval-' + i : null;
}

// A query of the editor: mode builder (AWS metric row), promql, sql, math.
function rowsToQueries(metrics) {
    let prev = [];
    return (metrics || []).map(row => {
        const strs = [], opts = {};
        row.forEach(it => { if (typeof it === 'string') strs.push(it); else Object.assign(opts, it); });
        const expanded = [];
        strs.forEach((s, i) => { if (s === '...') { for (let k = expanded.length; k < prev.length; k++) expanded.push(prev[k]); } else if (s === '.' && i < prev.length) expanded.push(prev[i]); else expanded.push(s); });
        if (expanded.length) prev = expanded;
        const q = {opts: opts};
        if (expanded.length >= 2) {
            q.mode = 'builder'; q.namespace = expanded[0]; q.metric = expanded[1]; q.dims = [];
            for (let k = 2; k + 1 < expanded.length; k += 2) q.dims.push([expanded[k], expanded[k + 1]]);
        } else if ((opts.queryLanguage || '').toLowerCase() === 'promql') q.mode = 'promql';
        else if (/^\s*select\b/i.test(opts.expression || '')) q.mode = 'sql';
        else q.mode = 'math';
        return q;
    });
}
function queriesToRows(qs) {
    return qs.map(q => {
        const opts = Object.assign({}, q.opts);
        Object.keys(opts).forEach(k => { if (opts[k] === '' || opts[k] === undefined) delete opts[k]; });
        if (q.mode === 'builder') {
            delete opts.expression; delete opts.queryLanguage;
            const row = [q.namespace || '', q.metric || ''];
            (q.dims || []).forEach(d => { if (d[0]) row.push(d[0], d[1] || ''); });
            if (Object.keys(opts).length) row.push(opts);
            return row;
        }
        delete opts.stat;
        if (q.mode === 'promql') opts.queryLanguage = 'PromQL'; else delete opts.queryLanguage;
        return [opts];
    });
}

function field(parent, label, input) {
    const g = el('div', {class: 'form-group'}, parent);
    const id = 'cwd-f-' + Math.random().toString(36).slice(2, 8);
    el('label', {for: id}, g, label);
    input.id = id; g.appendChild(input);
    return input;
}
function input(value, attrs) { const i = el('input', Object.assign({type: 'text'}, attrs || {})); i.value = value === undefined || value === null ? '' : value; return i; }
function select(options, value) {
    const s = el('select');
    options.forEach(o => { const [v, t] = Array.isArray(o) ? o : [o, o]; el('option', {value: v}, s, t); });
    s.value = value === undefined ? '' : value;
    return s;
}

function openPanel(index, isNew) {
    if (!editing) setEditing(true);
    loadCatalog();
    panel = {index: index, draft: clone(body.widgets[index]), isNew: !!isNew};
    $('[data-cwd-panel]').hidden = false;
    $('[data-cwd-panel-title]').textContent = (isNew ? 'New ' : 'Edit ') + panel.draft.type + ' widget';
    buildPanel();
    preview();
}
function closePanel(apply) {
    if (!panel) return;
    if (apply) { body.widgets[panel.index] = panel.draft; setDirty(true); }
    else if (panel.isNew) body.widgets.splice(panel.index, 1);
    panel = null;
    $('[data-cwd-panel]').hidden = true;
    renderGrid();
}
$('[data-cwd-panel-apply]').addEventListener('click', () => closePanel(true));
$$('[data-cwd-panel-close]').forEach(b => b.addEventListener('click', () => closePanel(false)));

const preview = debounce(() => {
    if (!panel) return;
    const box = $('[data-cwd-preview]');
    box.innerHTML = '';
    const target = el('div', {class: 'cwd-body'}, box);
    const w = panel.draft;
    if (w.type === 'text') { renderMarkdown(target, (w.properties || {}).markdown || ''); return; }
    if (w.type === 'metric' && !(w.properties.metrics || []).length) { el('p', {class: 'cwd-msg'}, target, 'Add a query to see a live preview.'); return; }
    target.setAttribute('aria-busy', 'true');
    fetchWidget(w, panel.index).then(d => draw(target, w, d)).catch(err => { target.innerHTML = ''; el('p', {class: 'cwd-msg cwd-err', role: 'alert'}, target, String(err.message || err)); })
        .finally(() => target.removeAttribute('aria-busy'));
}, 350);

function buildPanel() {
    const host = $('[data-cwd-panel-body]');
    host.innerHTML = '';
    const w = panel.draft, p = w.properties = w.properties || {};
    const changed = () => preview();
    const bind = (inp, set) => { inp.addEventListener('input', () => { set(inp.value); changed(); }); inp.addEventListener('change', () => { set(inp.value); changed(); }); return inp; };
    if (w.type === 'text') {
        const ta = el('textarea', {rows: 10});
        ta.value = p.markdown || '';
        field(host, 'Markdown', bind(ta, v => { p.markdown = v; }));
        return;
    }
    bind(field(host, 'Title', input(p.title)), v => { p.title = v; });
    if (w.type === 'alarm') {
        const ta = el('textarea', {rows: 5, placeholder: 'arn:aws:cloudwatch:' + (info.region || 'us-east-1') + ':' + info.account + ':alarm:my-alarm'});
        ta.value = (p.alarms || []).join('\n');
        field(host, 'Alarm ARNs (one per line)', bind(ta, v => { p.alarms = v.split('\n').map(s => s.trim()).filter(Boolean); }));
        return;
    }
    if (w.type === 'explorer') {
        const m = (p.metrics = p.metrics && p.metrics.length ? p.metrics : [{metricName: '', resourceType: '', stat: 'Average'}])[0];
        const row = el('div', {class: 'form-row'}, host);
        bind(field(row, 'Namespace', input(m.namespace || m.resourceType, {list: 'cwd-ns'})), v => { m.namespace = v; delete m.resourceType; });
        bind(field(row, 'Metric', input(m.metricName, {list: 'cwd-metric'})), v => { m.metricName = v; });
        bind(field(row, 'Statistic', select(['Average', 'Sum', 'Minimum', 'Maximum', 'SampleCount'], m.stat || 'Average')), v => { m.stat = v; });
        const row2 = el('div', {class: 'form-row'}, host);
        const lab = (p.labels || [])[0] || {};
        bind(field(row2, 'Filter dimension', input(lab.key, {list: 'cwd-dimname'})), v => { p.labels = [{key: v, value: (p.labels && p.labels[0] || {}).value || ''}]; });
        bind(field(row2, 'Filter value', input(lab.value)), v => { p.labels = [{key: (p.labels && p.labels[0] || {}).key || '', value: v}]; });
        bind(field(row2, 'One graph per (split by)', input(p.splitBy, {list: 'cwd-dimname'})), v => { p.splitBy = v; });
        return;
    }
    // metric widget
    const row = el('div', {class: 'form-row'}, host);
    bind(field(row, 'Visualization', select(Object.entries(VIEWS), p.view || 'timeSeries')), v => { p.view = v; });
    bind(field(row, 'Default statistic', input(p.stat || 'Average', {list: 'cwd-stat'})), v => { p.stat = v; });
    bind(field(row, 'Period (s)', input(p.period || '', {type: 'number', min: 1, step: 1})), v => { if (v) p.period = parseInt(v, 10); else delete p.period; });
    const row2 = el('div', {class: 'form-row'}, host);
    const st = el('input', {type: 'checkbox'}); st.checked = !!p.stacked;
    const stl = el('label', null, el('div', {class: 'form-group'}, row2)); stl.append(st, ' Stacked');
    st.addEventListener('change', () => { p.stacked = st.checked; if (!st.checked) delete p.stacked; changed(); });
    const sp = el('input', {type: 'checkbox'}); sp.checked = p.sparkline !== false;
    const spl = el('label', null, el('div', {class: 'form-group'}, row2)); spl.append(sp, ' Sparkline');
    sp.addEventListener('change', () => { p.sparkline = sp.checked; changed(); });
    const tr = el('input', {type: 'checkbox'}); tr.checked = !!p.setPeriodToTimeRange;
    const trl = el('label', null, el('div', {class: 'form-group'}, row2)); trl.append(tr, ' One value for the whole range');
    tr.addEventListener('change', () => { if (tr.checked) p.setPeriodToTimeRange = true; else delete p.setPeriodToTimeRange; changed(); });
    const row3 = el('div', {class: 'form-row'}, host);
    const ax = () => { p.yAxis = p.yAxis || {}; p.yAxis.left = p.yAxis.left || {}; return p.yAxis.left; };
    bind(field(row3, 'Y min', input(((p.yAxis || {}).left || {}).min, {type: 'number'})), v => { if (v === '') delete ax().min; else ax().min = parseFloat(v); });
    bind(field(row3, 'Y max', input(((p.yAxis || {}).left || {}).max, {type: 'number'})), v => { if (v === '') delete ax().max; else ax().max = parseFloat(v); });
    const th = horizontalAnnotations(p)[0] || {};
    const setTh = (k, v) => {
        const a = horizontalAnnotations(p)[0] || {};
        if (k === 'value') { if (v === '') { delete p.annotations; return; } a.value = parseFloat(v); } else a.label = v;
        if (typeof a.value === 'number') p.annotations = Object.assign({}, p.annotations || {}, {horizontal: [a]});
    };
    bind(field(row3, 'Threshold', input(th.value, {type: 'number'})), v => setTh('value', v));
    bind(field(row3, 'Threshold label', input(th.label)), v => setTh('label', v));

    el('h3', {class: 'cwd-h3'}, host, 'Queries');
    const qbox = el('div', null, host);
    let qs = rowsToQueries(p.metrics);
    const sync = () => { p.metrics = queriesToRows(qs); changed(); };
    const renderQueries = () => {
        qbox.innerHTML = '';
        qs.forEach((q, i) => {
            const card = el('div', {class: 'cwd-q'}, qbox);
            const head = el('div', {class: 'cwd-q-head'}, card);
            const idIn = input(q.opts.id || '', {class: 'cwd-q-id input-sm', placeholder: 'id', 'aria-label': 'Query id (for formulas)'});
            head.appendChild(idIn);
            idIn.addEventListener('change', () => { q.opts.id = idIn.value.trim(); sync(); });
            const seg = el('div', {class: 'cwd-seg', role: 'group', 'aria-label': 'Query language'}, head);
            [['builder', 'Builder'], ['math', 'Formula'], ['sql', 'SQL'], ['promql', 'PromQL']].forEach(([m, t]) => {
                const b = el('button', {type: 'button', 'aria-pressed': String(q.mode === m)}, seg, t);
                b.addEventListener('click', () => { switchMode(q, m); renderQueries(); sync(); });
            });
            const vis = el('input', {type: 'checkbox', 'aria-label': 'Show this query'}); vis.checked = q.opts.visible !== false;
            const vl = el('label', {class: 'hint'}, head); vl.append(vis, ' visible');
            vis.addEventListener('change', () => { if (vis.checked) delete q.opts.visible; else q.opts.visible = false; sync(); });
            const rm = el('button', {type: 'button', class: 'btn btn-sm btn-danger'}, head, 'Remove');
            rm.addEventListener('click', () => { qs.splice(i, 1); renderQueries(); sync(); });
            if (q.mode === 'builder') builderFields(card, q, sync, renderQueries, (expr, label) => { qs.push({mode: 'math', opts: {expression: expr, label: label}}); renderQueries(); sync(); });
            else {
                const ta = el('textarea', {rows: 3, spellcheck: 'false', placeholder: q.mode === 'promql' ? 'sum by (instance) (rate(http_requests_total[5m]))' : q.mode === 'sql' ? 'SELECT AVG(CPUUtilization) FROM SCHEMA("AWS/EC2", InstanceId) GROUP BY InstanceId ORDER BY AVG() DESC LIMIT 10' : 'm1 / m2 * 100'});
                ta.value = q.opts.expression || '';
                field(card, q.mode === 'promql' ? 'PromQL' : q.mode === 'sql' ? 'Metrics Insights (SQL)' : 'Formula over query ids', ta);
                ta.addEventListener('input', () => { q.opts.expression = ta.value; sync(); });
            }
            const r = el('div', {class: 'form-row'}, card);
            const lab = field(r, 'Label', input(q.opts.label)); lab.addEventListener('input', () => { q.opts.label = lab.value; sync(); });
            const col = field(r, 'Color', input(q.opts.color || PALETTE[i % PALETTE.length], {type: 'color'})); col.addEventListener('change', () => { q.opts.color = col.value; sync(); });
            const yax = field(r, 'Y axis', select([['', 'left'], ['right', 'right']], q.opts.yAxis || '')); yax.addEventListener('change', () => { q.opts.yAxis = yax.value; sync(); });
        });
        const add = el('div', {class: 'form-row'}, qbox);
        [['builder', '+ Metric'], ['math', '+ Formula'], ['sql', '+ SQL'], ['promql', '+ PromQL']].forEach(([m, t]) => {
            const b = el('button', {type: 'button', class: 'btn btn-sm btn-secondary'}, add, t);
            b.addEventListener('click', () => {
                const q = {mode: m, opts: {}, dims: []};
                if (m === 'math') q.opts.expression = qs.filter(x => x.mode !== 'math').map((x, k) => x.opts.id || ('m' + (k + 1))).slice(0, 2).join(' / ') || 'm1';
                qs.push(q); renderQueries(); sync();
            });
        });
    };
    function switchMode(q, m) {
        if (m === q.mode) return;
        if (q.mode === 'builder' && m === 'sql' && q.metric) {
            const where = (q.dims || []).filter(d => d[0] && d[1] && d[1] !== '*').map(d => quoteIdent(d[0]) + " = '" + d[1].replace(/'/g, "\\'") + "'");
            const fn = {Sum: 'SUM', Minimum: 'MIN', Maximum: 'MAX', SampleCount: 'COUNT'}[q.opts.stat || p.stat] || 'AVG';
            q.opts.expression = 'SELECT ' + fn + '(' + quoteIdent(q.metric) + ') FROM ' + quoteIdent(q.namespace) + (where.length ? ' WHERE ' + where.join(' AND ') : '');
        } else if (q.mode === 'builder' && m === 'promql' && q.metric) {
            const sel = (q.dims || []).filter(d => d[0] && d[1]).map(d => d[0].replace(/[^A-Za-z0-9_]/g, '_') + '="' + d[1] + '"');
            sel.unshift('cloudwatch_namespace="' + q.namespace + '"');
            q.opts.expression = q.metric.replace(/[^A-Za-z0-9_:]/g, '_') + '{' + sel.join(', ') + '}';
        } else if (m !== 'builder' && !q.opts.expression) q.opts.expression = '';
        q.mode = m;
    }
    renderQueries();
    if (!qs.length) { qs.push({mode: 'builder', opts: {}, dims: []}); renderQueries(); }
}
function quoteIdent(s) { return /^[A-Za-z_][A-Za-z0-9_]*$/.test(s || '') ? s : '"' + String(s || '').replace(/"/g, '\\"') + '"'; }

function builderFields(card, q, sync, rerender, addFormula) {
    const r = el('div', {class: 'form-row'}, card);
    const ns = field(r, 'Namespace (from)', input(q.namespace, {list: 'cwd-ns'}));
    const mn = field(r, 'Metric', input(q.metric, {list: 'cwd-metric', placeholder: 'start typing…'}));
    const stat = field(r, 'Statistic', input(q.opts.stat || '', {list: 'cwd-stat', placeholder: 'widget default'}));
    ns.addEventListener('change', () => { q.namespace = ns.value; sync(); });
    mn.addEventListener('change', () => {
        q.metric = mn.value;
        if (!q.namespace) {
            const m = (catalog.metrics || []).find(x => x.metricName === mn.value);
            if (m) { q.namespace = m.namespace; ns.value = m.namespace; }
        }
        sync();
    });
    stat.addEventListener('change', () => { q.opts.stat = stat.value; sync(); });
    const dims = el('div', {class: 'cwd-dims'}, card);
    el('span', {class: 'hint'}, dims, 'Dimensions (by): every dimension of the metric, in any order. Use $var or a property variable to template them.');
    (q.dims = q.dims || []).forEach((d, i) => {
        const line = el('div', {class: 'cwd-dim'}, dims);
        const n = input(d[0], {list: 'cwd-dimname', placeholder: 'name', 'aria-label': 'Dimension name'});
        const v = input(d[1], {list: dimValueList(d[0]) || '', placeholder: 'value', 'aria-label': 'Dimension value'});
        const x = el('button', {type: 'button', class: 'btn btn-sm btn-secondary', 'aria-label': 'Remove dimension'}, null, '×');
        line.append(n, v, x);
        n.addEventListener('change', () => { d[0] = n.value; const l = dimValueList(n.value); if (l) v.setAttribute('list', l); sync(); });
        v.addEventListener('change', () => { d[1] = v.value; sync(); });
        x.addEventListener('click', () => { q.dims.splice(i, 1); rerender(); sync(); });
    });
    const add = el('button', {type: 'button', class: 'btn btn-sm btn-secondary'}, dims, '+ Dimension');
    add.addEventListener('click', () => { q.dims.push(['', '']); rerender(); });
    const f = el('div', {class: 'form-row'}, card);
    const fn = field(f, 'Function', select([['', 'none'], ['RATE', 'rate (per second)'], ['DIFF', 'diff'], ['FILL', 'fill gaps with 0']], ''));
    fn.addEventListener('change', () => {
        if (!fn.value) return;
        const id = q.opts.id || ('q' + Math.random().toString(36).slice(2, 6));
        q.opts.id = id; q.opts.visible = false;
        const expr = fn.value === 'FILL' ? 'FILL(' + id + ', 0)' : fn.value + '(' + id + ')';
        addFormula(expr, (q.opts.label || q.metric || id) + ' ' + fn.value.toLowerCase());
    });
    const top = field(f, 'Group by → SQL top N', input('', {list: 'cwd-dimname', placeholder: 'dimension'}));
    top.addEventListener('change', () => {
        if (!top.value || !q.metric) return;
        const fnName = {Sum: 'SUM', Minimum: 'MIN', Maximum: 'MAX', SampleCount: 'COUNT'}[q.opts.stat] || 'AVG';
        const where = (q.dims || []).filter(d => d[0] && d[1] && d[0] !== top.value).map(d => quoteIdent(d[0]) + " = '" + d[1].replace(/'/g, "\\'") + "'");
        q.mode = 'sql';
        q.opts.expression = 'SELECT ' + fnName + '(' + quoteIdent(q.metric) + ') FROM ' + quoteIdent(q.namespace) + (where.length ? ' WHERE ' + where.join(' AND ') : '') +
            ' GROUP BY ' + quoteIdent(top.value) + ' ORDER BY ' + fnName + '() DESC LIMIT 10';
        delete q.opts.stat;
        sync(); rerender();
    });
}

// ---------- variables editor ----------
function openVariablesPanel() {
    if (!editing) setEditing(true);
    loadCatalog();
    panel = {index: -1, draft: clone(body.variables || []), vars: true};
    $('[data-cwd-panel]').hidden = false;
    $('[data-cwd-panel-title]').textContent = 'Dashboard variables';
    $('[data-cwd-preview]').innerHTML = '<p class="hint">Variables appear in the toolbar; their values go in the URL. A <strong>property</strong> variable sets a dimension in every metric row; a <strong>pattern</strong> variable replaces text (e.g. <code>$host</code>) in every query, including PromQL and SQL.</p>';
    const host = $('[data-cwd-panel-body]');
    const render = () => {
        host.innerHTML = '';
        const box = el('div', {class: 'cwd-vars-editor'}, host);
        panel.draft.forEach((v, i) => {
            const line = el('div', {class: 'cwd-var'}, box);
            const typ = field(line, 'Type', select([['property', 'property (dimension)'], ['pattern', 'pattern ($text)']], v.type));
            const key = field(line, v.type === 'pattern' ? 'Pattern (regex)' : 'Dimension', input(v.type === 'pattern' ? v.pattern : v.property, {list: v.type === 'pattern' ? '' : 'cwd-dimname'}));
            const def = field(line, 'Default value', input(v.defaultValue, {list: dimValueList(v.property) || ''}));
            const rm = el('button', {type: 'button', class: 'btn btn-sm btn-danger'}, line, 'Remove');
            typ.addEventListener('change', () => { v.type = typ.value; if (v.type === 'pattern') { v.pattern = v.pattern || '\\$' + v.id; delete v.property; } else { v.property = v.property || ''; delete v.pattern; } render(); });
            key.addEventListener('change', () => {
                if (v.type === 'pattern') v.pattern = key.value;
                else { v.property = key.value; v.id = key.value.replace(/[^A-Za-z0-9_]/g, '_') || v.id; if (!v.label || /^Variable \d+$/.test(v.label)) v.label = key.value; }
            });
            def.addEventListener('change', () => { v.defaultValue = def.value; });
            rm.addEventListener('click', () => { panel.draft.splice(i, 1); render(); });
        });
        const add = el('button', {type: 'button', class: 'btn btn-sm btn-secondary'}, host, '+ Variable');
        add.addEventListener('click', () => {
            const n = panel.draft.length + 1;
            panel.draft.push({type: 'property', property: '', inputType: 'select', id: 'var' + n, label: 'Variable ' + n, defaultValue: '', visible: true});
            render();
        });
    };
    render();
}
const origClose = closePanel;
closePanel = function (apply) {
    if (panel && panel.vars) {
        if (apply) {
            const vars = panel.draft.filter(v => (v.type === 'pattern' ? v.pattern : v.property));
            vars.forEach(v => { if (!v.inputType) v.inputType = v.type === 'pattern' ? 'input' : 'select'; });
            if (vars.length) body.variables = vars; else delete body.variables;
            setDirty(true);
            renderVariables();
        }
        panel = null;
        $('[data-cwd-panel]').hidden = true;
        renderGrid();
        return;
    }
    origClose(apply);
};

// ---------- toolbar actions ----------
function save() {
    showError('');
    pinPositions();
    return fetch(path('/api/dashboards/' + encodeURIComponent(info.name) + '?account=' + encodeURIComponent(info.account)), {
        method: 'PUT', headers: {'Content-Type': 'application/json'}, credentials: 'same-origin', body: JSON.stringify(body),
    }).then(r => r.json().catch(() => ({ok: r.ok, error: 'HTTP ' + r.status}))).then(res => {
        if (!res.ok) {
            const msgs = (res.messages || []).map(m => (m.dataPath ? m.dataPath + ': ' : '') + m.message);
            showError('Not saved: ' + (res.error || msgs.join('; ') || 'invalid dashboard'));
            return;
        }
        original = JSON.stringify(body);
        setDirty(false);
        setEditing(false);
        renderGrid();
        if (typeof announce === 'function') announce('Dashboard saved');
    }).catch(err => showError('Not saved: ' + err));
}
function openJSON() {
    $('[data-cwd-json]').value = JSON.stringify(body, null, 2);
    $('[data-cwd-json]').readOnly = !info.canEdit;
    $('[data-cwd-json-messages]').innerHTML = '';
    openDialog('json');
}
function validateJSON() {
    const out = $('[data-cwd-json-messages]');
    out.innerHTML = ''; out.classList.remove('cwd-valid');
    const text = $('[data-cwd-json]').value;
    try { JSON.parse(text); } catch (e) { el('li', null, out, 'Invalid JSON: ' + e.message); return Promise.resolve(false); }
    return fetch(path('/api/dashboards/validate'), {method: 'POST', headers: {'Content-Type': 'application/json'}, credentials: 'same-origin', body: text})
        .then(r => r.json()).then(res => {
            (res.messages || []).forEach(m => el('li', null, out, (m.dataPath || '/') + ': ' + m.message));
            if (res.ok) { out.classList.add('cwd-valid'); el('li', null, out, 'Valid dashboard body.'); }
            return res.ok;
        });
}
function openTerraform() {
    const pre = $('[data-cwd-tf]');
    pre.textContent = 'Generating…';
    openDialog('terraform');
    fetch(path('/api/dashboards/terraform?name=' + encodeURIComponent(info.name)), {method: 'POST', headers: {'Content-Type': 'application/json'}, credentials: 'same-origin', body: JSON.stringify(body)})
        .then(r => r.text()).then(t => { pre.textContent = t; }).catch(err => { pre.textContent = String(err); });
}
function sharesURL(suffix) { return path('/api/dashboards/' + encodeURIComponent(info.name) + '/shares' + (suffix || '') + '?account=' + encodeURIComponent(info.account)); }
function loadShares() {
    const tb = $('[data-cwd-shares]');
    tb.innerHTML = '';
    fetch(sharesURL(), {credentials: 'same-origin'}).then(parse).then(list => {
        if (!list.length) { const tr = el('tr', null, tb); el('td', {colspan: 6, class: 'hint'}, tr, 'No share link.'); }
        list.forEach(s => {
            const tr = el('tr', null, tb);
            el('td', {class: 'mono'}, tr, '…' + s.id.slice(0, 8));
            el('td', {class: 'cell-wrap'}, tr, new Date(s.createdAt).toLocaleString() + (s.createdBy ? ' by ' + s.createdBy : ''));
            el('td', null, tr, s.expiresAt ? new Date(s.expiresAt).toLocaleString() : 'never');
            el('td', null, tr, s.start ? s.start + (s.end ? ' → ' + s.end : '') : 'viewer');
            el('td', {class: 'num'}, tr, String(s.accesses));
            const b = el('button', {type: 'button', class: 'btn btn-sm btn-danger'}, el('td', null, tr), 'Revoke');
            b.addEventListener('click', () => {
                window.openawsConfirm({ message: 'Revoke this link? Anyone using it loses access.', confirmLabel: 'Revoke', danger: true }).then(ok => {
                    if (ok) fetch(sharesURL('/' + encodeURIComponent(s.id)), {method: 'DELETE', credentials: 'same-origin'}).then(loadShares);
                });
            });
        });
    }).catch(err => { const tr = el('tr', null, tb); el('td', {colspan: 6, class: 'cwd-err'}, tr, String(err.message || err)); });
}
function createShare() {
    const fixed = $('[data-cwd-share-range]').value === 'current';
    const req = {expiresInHours: parseInt($('[data-cwd-share-exp]').value, 10), start: fixed ? range.start : '', end: fixed ? range.end : ''};
    fetch(sharesURL(), {method: 'POST', headers: {'Content-Type': 'application/json'}, credentials: 'same-origin', body: JSON.stringify(req)})
        .then(parse).then(s => {
            const box = $('[data-cwd-share-new]');
            const url = location.origin + path(s.url);
            box.textContent = 'Link created (shown once): ';
            el('code', {id: 'cwd-share-url'}, box, url);
            el('button', {type: 'button', class: 'btn btn-sm btn-secondary btn-copy', 'data-copy': 'cwd-share-url'}, box, 'Copy');
            box.hidden = false;
            loadShares();
        }).catch(err => showError(String(err.message || err)));
}
root.addEventListener('click', ev => {
    const b = ev.target.closest('[data-cwd-action]');
    if (!b) return;
    switch (b.dataset.cwdAction) {
    case 'edit': setEditing(true); break;
    case 'add': openPicker(); break;
    case 'variables': openVariablesPanel(); break;
    case 'save': save(); break;
    case 'cancel':
        if (!dirty) { body = JSON.parse(original); setDirty(false); setEditing(false); renderVariables(); renderGrid(); break; }
        window.openawsConfirm({ message: 'Discard unsaved changes?', confirmLabel: 'Discard', danger: true }).then(ok => {
            if (!ok) return;
            body = JSON.parse(original); setDirty(false); setEditing(false); renderVariables(); renderGrid();
        });
        break;
    case 'json': openJSON(); break;
    case 'terraform': openTerraform(); break;
    case 'share': $('[data-cwd-share-new]').hidden = true; loadShares(); openDialog('share'); break;
    }
});
const jv = $('[data-cwd-json-validate]'); if (jv) jv.addEventListener('click', validateJSON);
const ja = $('[data-cwd-json-apply]');
if (ja) ja.addEventListener('click', () => validateJSON().then(ok => {
    if (!ok) return;
    body = JSON.parse($('[data-cwd-json]').value);
    if (!editing) setEditing(true);
    setDirty(true); renderVariables(); renderGrid();
    $('[data-cwd-dialog="json"]').close();
}));
const sc = $('[data-cwd-share-create]'); if (sc) sc.addEventListener('click', createShare);

// "Variables" button, shown while editing.
const addBtn = $('[data-cwd-action="add"]');
if (addBtn) {
    const vb = el('button', {type: 'button', class: 'btn btn-sm btn-secondary', 'data-cwd-action': 'variables', hidden: ''}, null, 'Variables');
    addBtn.after(vb);
}
// Edit, Share and JSON apply need PutDashboard; built-in dashboards are read-only.
$$('[data-cwd-editor-only]').forEach(b => { if (!info.canEdit) b.hidden = true; });

// The shared unsaved-edit guard asks before leaving a dashboard with changes.
window.openawsGuardUnsaved(() => dirty);

// ---------- meta, refresh hook, first render ----------
const meta = $('[data-cwd-meta]');
if (meta) {
    const parts = [];
    if (info.builtin) parts.push('Built-in dashboard (read-only): clone it from the dashboard list to edit it.');
    else if (shared) parts.push('Read-only shared view.');
    if (info.createdBy) parts.push('Created by ' + info.createdBy + '.');
    if (info.lastModified) parts.push('Last modified ' + new Date(info.lastModified).toLocaleString() + (info.modifiedBy ? ' by ' + info.modifiedBy : '') + '.');
    if (!info.promql && !shared) parts.push('PromQL queries are disabled (prometheus.enabled: false).');
    meta.textContent = parts.join(' ');
}
// The panel header's Refresh control (and its auto-refresh) reloads the
// widgets in place; it never re-renders the page, so edits are kept.
window.openawsRefresh = () => (editing || panel ? Promise.resolve() : reloadAll(true));
syncRangeUI();
renderVariables();
renderGrid();
if (params.get('edit') === '1' && info.canEdit) setEditing(true);
let lastWidth = $('[data-cwd-grid]').clientWidth;
new ResizeObserver(debounce(() => {
    const w = $('[data-cwd-grid]').clientWidth;
    if (w === lastWidth) return;
    lastWidth = w;
    widgetState.forEach((st, card) => draw($('.cwd-body', card), st.widget, st.data));
}, 150)).observe($('[data-cwd-grid]'));
}
if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start); else start();
})();
