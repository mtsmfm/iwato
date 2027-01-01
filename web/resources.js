// The sandboxes' resources (resources.go, GET /api/resources): the row in
// the card's header, the Resources tab, the sidebar's lines and totals,
// and the settings' section. The numbers and their levels are worked out
// here without the DOM (tested by ui-behavior-tests.cjs).
(() => {
  'use strict';

  const t = (key, params) => window.IwatoI18n.t(key, params);
  const GiB = 1024 ** 3;
  const historyMs = 10 * 60 * 1000;
  const num = (v) => typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : null;
  const gb = (bytes) => (bytes / GiB).toFixed(1);
  // ratio 0..1: amber from 80 %, red from 95 %.
  const level = (ratio) => ratio == null ? '' : ratio >= 0.95 ? 'crit' : ratio >= 0.8 ? 'warn' : '';

  function settingsView(d) {
    return { hide: d?.hide === true };
  }

  function usageView(r) {
    if (!r || typeof r !== 'object') return null;
    const mem = r.memory && typeof r.memory === 'object' ? r.memory : null;
    const gpu = r.gpu && typeof r.gpu === 'object' && num(r.gpu.total) ? r.gpu : null;
    const disk = r.disk && typeof r.disk === 'object' ? r.disk : null;
    return {
      running: r.running === true, at: num(r.at) || 0, cpu: num(r.cpu), cores: num(r.cores) || 0, cpuLimit: num(r.cpuLimit) || 0,
      memory: mem && num(mem.limit) ? { used: num(mem.used) || 0, current: num(mem.current) || 0, anon: num(mem.anon) || 0, cache: num(mem.cache) || 0, limit: mem.limit } : null,
      gpu: gpu ? { used: num(gpu.used) || 0, total: gpu.total, util: num(gpu.util) || 0, noPerProcess: gpu.noPerProcess === true } : null,
      disk: disk ? {
        total: num(disk.total) || 0, at: num(disk.at) || 0, measuring: disk.measuring === true,
        top: (Array.isArray(disk.top) ? disk.top : []).filter((f) => f && typeof f.path === 'string' && num(f.size) != null).slice(0, 16).map((f) => ({ path: f.path.slice(0, 300), size: f.size }))
      } : null
    };
  }

  // Store keeps the last answer and, per sandbox, the CPU and memory of the
  // last 10 minutes this page saw.
  class Store {
    constructor() { this.usage = new Map(); this.history = new Map(); this.host = { cpus: 0, memory: 0 }; this.settings = settingsView(null); this.loaded = false; }

    update(data, now = Date.now()) {
      this.loaded = true;
      this.settings = settingsView(data?.settings);
      this.host = { cpus: num(data?.host?.cpus) || 0, memory: num(data?.host?.memory) || 0 };
      const seen = new Set();
      for (const [name, raw] of Object.entries(data?.sandboxes && typeof data.sandboxes === 'object' ? data.sandboxes : {}).slice(0, 64)) {
        const u = usageView(raw);
        if (!u) continue;
        seen.add(name);
        this.usage.set(name, u);
        const h = this.history.get(name) || [];
        if (!u.running) { this.history.delete(name); continue; }
        if (u.at && u.memory && (!h.length || h[h.length - 1].at !== u.at)) h.push({ at: u.at, cpu: u.cpu, mem: u.memory.used });
        while (h.length && h[0].at < now - historyMs) h.shift();
        this.history.set(name, h);
      }
      for (const name of [...this.usage.keys()]) if (!seen.has(name)) { this.usage.delete(name); this.history.delete(name); }
    }

    get(name) { return this.usage.get(name) || null; }
  }

  // The header's metrics: running, CPU, memory and the GPU; stopped, the
  // home. short is the narrow header's value.
  // Room for the largest value (used = the limit), in ch, long and short:
  // the header's other items do not move as the numbers change.
  const widths = (limit) => [(gb(limit) + '/' + gb(limit) + ' GB').length, (gb(limit) + 'G').length];

  function headerMetrics(u) {
    if (!u) return [];
    if (!u.running) return u.disk && u.disk.at ? [{ key: 'home', label: t('res.home'), value: gb(u.disk.total) + ' GB', short: gb(u.disk.total) + 'G', ratio: null, level: '' }] : [];
    if (u.cpu == null && !u.memory) return [];
    const out = [];
    // CPU needs two reads: a dash holds its place until then.
    const cpu = u.cpu == null ? '–' : Math.round(u.cpu) + '%';
    out.push({ key: 'cpu', label: 'CPU', value: cpu, short: cpu, width: [4, 4], ratio: u.cpu == null ? 0 : u.cpu / 100, level: u.cpu == null ? '' : level(u.cpu / 100) });
    if (u.memory) {
      const r = u.memory.used / u.memory.limit;
      out.push({ key: 'memory', label: t('res.memory'), value: gb(u.memory.used) + '/' + gb(u.memory.limit) + ' GB', short: gb(u.memory.used) + 'G', width: widths(u.memory.limit), ratio: r, level: level(r) });
    }
    if (u.gpu) {
      const r = u.gpu.used / u.gpu.total;
      out.push({ key: 'gpu', label: 'GPU', value: gb(u.gpu.used) + '/' + gb(u.gpu.total) + ' GB', short: gb(u.gpu.used) + 'G', width: widths(u.gpu.total), ratio: r, level: level(r) });
    }
    return out;
  }

  // The running sandboxes together against the PC: cores used, memory
  // used, and the GPU (nvidia-smi gives the whole GPU's, so the largest).
  function totals(store, running) {
    let cores = 0, memory = 0, gpu = null, count = 0;
    for (const name of running) {
      const u = store.get(name);
      count++;
      if (!u?.running) continue;
      cores += u.cores;
      if (u.memory) memory += u.memory.used;
      if (u.gpu && (!gpu || u.gpu.used > gpu.used)) gpu = { used: u.gpu.used, total: u.gpu.total };
    }
    const { cpus, memory: hostMemory } = store.host;
    return {
      count,
      cpu: { used: cores, total: cpus, ratio: cpus ? cores / cpus : null, level: cpus ? level(cores / cpus) : '' },
      memory: { used: memory, total: hostMemory, ratio: hostMemory ? memory / hostMemory : null, level: hostMemory ? level(memory / hostMemory) : '' },
      gpu: gpu && { ...gpu, ratio: gpu.used / gpu.total, level: level(gpu.used / gpu.total) }
    };
  }

  // When a home was measured: minutes ago today, else the date.
  function measured(seconds, now = Date.now()) {
    const ago = Math.max(0, Math.round((now / 1000 - seconds) / 60));
    if (ago < 1) return t('res.ago.now');
    if (ago < 60) return t('res.ago.minutes', { minutes: ago });
    return window.IwatoI18n.date(seconds * 1000, { dateStyle: 'short', timeStyle: 'short' });
  }

  // subscriptionView keeps what the sidebar shows of GET /api/usage (usage.go).
  const usageServices = { claude: 'Claude', codex: 'Codex', gemini: 'Gemini' };
  const usageCLIs = { claude: 'claude', codex: 'codex', gemini: 'agy' };
  const usageCodes = ['usage_no_cli', 'usage_failed'];
  function subscriptionView(d) {
    const time = (v) => typeof v === 'string' && Number.isFinite(Date.parse(v)) ? v : '';
    return (Array.isArray(d?.services) ? d.services : []).filter((r) => usageServices[r?.service]).slice(0, 4).map((r) => ({
      service: r.service, name: usageServices[r.service], at: time(r.at),
      code: usageCodes.includes(r.code) ? r.code : '', cli: usageCLIs[r.service],
      windows: (Array.isArray(r.windows) ? r.windows : []).filter((w) => /^(\d{1,3}h|7d(-opus|-sonnet)?)$/.test(w?.kind) || (/^(5h|7d)-model$/.test(w?.kind) && typeof w.model === 'string' && w.model))
        .filter((w) => Number.isFinite(w.used)).slice(0, 8)
        .map((w) => ({ kind: w.kind, model: w.kind.endsWith('-model') ? w.model.slice(0, 40) : '', used: Math.max(0, Math.min(100, w.used)), resetsAt: time(w.resetsAt), hours: windowHours(w.kind),
          forecast: Number.isFinite(w.forecast?.atReset) ? { atReset: Math.max(0, w.forecast.atReset), fullAt: time(w.forecast.fullAt) } : null }))
    }));
  }

  // windowHours is a window's length from its kind (5h, 7d-opus), as usage_history.go.
  function windowHours(kind) {
    const m = /^(\d{1,3})([hd])(-|$)/.exec(kind || '');
    return m ? Number(m[1]) * (m[2] === 'd' ? 24 : 1) : 0;
  }

  // historyView checks /api/usage/history: each window's readings as
  // [time ms, percent, reset ms or 0], oldest first.
  function historyView(d) {
    return (Array.isArray(d?.windows) ? d.windows : []).slice(0, 8).map((w) => ({
      kind: typeof w?.kind === 'string' ? w.kind : '', model: typeof w?.model === 'string' ? w.model.slice(0, 40) : '',
      points: (Array.isArray(w?.points) ? w.points : []).filter((p) => Array.isArray(p) && Number.isFinite(p[0]) && Number.isFinite(p[1])).map((p) => [p[0], Math.max(0, Math.min(100, p[1])), Number.isFinite(p[2]) ? p[2] : 0]).sort((a, b) => a[0] - b[0])
    }));
  }

  // pace: how far through its window a reading is (0-1), for the even-pace mark.
  function pace(w, now) {
    if (!w.hours || !w.resetsAt) return null;
    const left = (Date.parse(w.resetsAt) - now) / 3600e3;
    return left < 0 || left > w.hours ? null : 1 - left / w.hours;
  }

  // What a column of the usage shows, all by default and hidden with none; the
  // choice is per browser.
  const usageParts = ['used', 'left', 'bar'];
  function usageColumns() {
    let saved = null;
    try { saved = JSON.parse(localStorage.getItem('iwato-usage')); } catch (_) { /* storage unavailable */ }
    const of = (v) => usageParts.filter((p) => !Array.isArray(v) || v.includes(p));
    return { '5h': of(saved?.['5h']), '7d': of(saved?.['7d']) };
  }
  function saveUsageColumns(columns) {
    try { localStorage.setItem('iwato-usage', JSON.stringify(columns)); } catch (_) { /* storage unavailable */ }
  }

  // duration as 「3日4時間」 / "3d 4h".
  function duration(hours) {
    const m = Math.max(0, Math.round(hours * 60));
    const d = Math.floor(m / 1440), h = Math.floor(m / 60) % 24, mm = m % 60;
    if (d) return t(h ? 'usage.dur.dh' : 'usage.dur.d', { d, h });
    if (h) return t(mm ? 'usage.dur.hm' : 'usage.dur.h', { h, m: mm });
    return t('usage.dur.m', { m: mm });
  }

  // roughly is a duration in its largest unit: 「3日」 / "3d".
  function roughly(hours) {
    const m = Math.max(0, Math.floor(hours * 60));
    if (m >= 1440) return t('usage.dur.d', { d: Math.floor(m / 1440) });
    return m >= 60 ? t('usage.dur.h', { h: Math.floor(m / 60) }) : t('usage.dur.m', { m });
  }

  function make({ element, button, panelHeader, api, onAuth }) {
    const bar = (ratio, lvl, className = 'res-bar') => {
      const b = element('span', className);
      const fill = element('i', lvl);
      fill.style.width = Math.min(100, Math.max(0, (ratio || 0) * 100)).toFixed(0) + '%';
      b.append(fill);
      return b;
    };

    // The header's row: a button that opens the Resources tab.
    class Row {
      constructor(open) {
        this.root = element('button', 'res-row');
        this.root.type = 'button';
        this.root.hidden = true;
        this.root.addEventListener('click', open);
        this.shown = '';
      }

      update(u, s) {
        const metrics = s.hide ? [] : headerMetrics(u);
        const key = JSON.stringify(metrics) + t('res.open');
        this.root.hidden = !metrics.length;
        if (key === this.shown) return;
        this.shown = key;
        this.root.title = t('res.open');
        this.root.setAttribute('aria-label', t('res.open') + ': ' + metrics.map((m) => m.label + ' ' + m.value).join(', '));
        this.root.replaceChildren(...metrics.map((m) => {
          const node = element('span', 'res-metric res-' + m.key + (m.level ? ' ' + m.level : ''));
          const value = element('b');
          const long = element('span', 'res-long', m.value), short = element('span', 'res-short', m.short);
          if (m.width) { long.style.minWidth = m.width[0] + 'ch'; short.style.minWidth = m.width[1] + 'ch'; }
          value.append(long, short);
          node.append(element('span', 'res-label', m.label), value);
          if (m.ratio != null) node.append(bar(m.ratio, '', 'res-mini'));
          return node;
        }));
      }
    }

    const svgNS = 'http://www.w3.org/2000/svg';
    // A line over the last 10 minutes, scaled to max.
    function spark(points, max, color) {
      if (typeof document.createElementNS !== 'function' || points.length < 2) return element('div', 'res-spark-empty', t('res.collecting'));
      const w = 300, h = 60, p = 2, first = points[0].at, span = Math.max(1, points[points.length - 1].at - first);
      const x = (pt) => p + (pt.at - first) / span * (w - 2 * p);
      const y = (v) => h - p - Math.min(1, v / max) * (h - 2 * p);
      const line = points.map((pt, i) => (i ? 'L' : 'M') + x(pt).toFixed(1) + ' ' + y(pt.v).toFixed(1)).join(' ');
      const svg = document.createElementNS(svgNS, 'svg');
      svg.setAttribute('class', 'res-spark');
      svg.setAttribute('viewBox', '0 0 ' + w + ' ' + h);
      svg.setAttribute('preserveAspectRatio', 'none');
      svg.setAttribute('role', 'img');
      svg.setAttribute('aria-label', t('res.last10'));
      const path = (d, attrs) => { const e = document.createElementNS(svgNS, 'path'); e.setAttribute('d', d); for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, v); return e; };
      svg.append(path(line + ' L ' + x(points[points.length - 1]).toFixed(1) + ' ' + h + ' L ' + p + ' ' + h + ' Z', { fill: color, 'fill-opacity': '.12' }),
        path(line, { fill: 'none', stroke: color, 'stroke-width': '1.6', 'vector-effect': 'non-scaling-stroke' }));
      return svg;
    }

    // The Resources tab.
    class Panel {
      // onShow is called when the panel opens; parts go above the usage.
      constructor(sandbox, store, parts, onShow) {
        this.sandbox = sandbox;
        this.onShow = onShow;
        this.store = store;
        this.root = element('section', 'side-panel res-panel');
        this.root.setAttribute('aria-label', t('tab.resources'));
        this.root.hidden = true;
        this.closeButton = button('button-subtle', t('common.close'), () => this.onClose?.());
        this.body = element('div', 'res-detail');
        this.status = element('p', 'panel-meta');
        this.status.setAttribute('role', 'status');
        this.root.append(panelHeader({ key: 'res.title' }, this.closeButton), ...parts, this.status, this.body);
      }

      show() { this.root.hidden = false; this.render(); this.onShow?.(); }
      hide() { this.root.hidden = true; }

      section(title, note) {
        const sec = element('section', 'res-sec');
        const head = element('h4', 'res-head', title);
        if (note) head.append(element('small', '', note));
        sec.append(head);
        this.body.append(sec);
        return sec;
      }

      big(value, note) {
        const b = element('div', 'res-big', value);
        if (note) b.append(element('small', '', note));
        return b;
      }

      render() {
        if (this.root.hidden) return;
        const u = this.store.get(this.sandbox.name);
        this.body.replaceChildren();
        if (this.store.settings.hide) { this.status.textContent = ''; return; }
        this.status.textContent = !u || (u.running && !u.memory && !u.disk) ? t('res.collecting') : u.running ? '' : t('res.stopped');
        if (!u) return;
        const hist = this.store.history.get(this.sandbox.name) || [];
        if (u.running && u.memory) {
          const cpu = this.section('CPU', t('res.cpu.note', { cores: u.cpuLimit ? +u.cpuLimit.toFixed(1) : '?' }));
          cpu.append(this.big(u.cpu == null ? '–' : Math.round(u.cpu) + '%', t('res.cpu.cores', { cores: u.cores.toFixed(1) })),
            spark(hist.filter((p) => p.cpu != null).map((p) => ({ at: p.at, v: p.cpu })), 100, '#8ddeba'));
          if (u.cpu != null) cpu.dataset.level = level(u.cpu / 100);
          const m = u.memory;
          const mem = this.section(t('res.memory'), t('res.memory.note', { limit: gb(m.limit) }));
          mem.dataset.level = level(m.used / m.limit);
          const used = Math.max(0, m.current - m.cache);
          const stack = element('div', 'res-stack');
          stack.setAttribute('aria-label', t('res.memory.breakdown'));
          for (const [v, cls] of [[used, 'res-used'], [m.cache, 'res-cache']]) {
            const part = element('i', cls);
            part.style.width = (Math.min(1, v / m.limit) * 100).toFixed(1) + '%';
            stack.append(part);
          }
          const legend = element('div', 'res-legend');
          legend.append(element('span', 'res-used', t('res.memory.used', { size: gb(used) })), element('span', 'res-cache', t('res.memory.cache', { size: gb(m.cache) })),
            element('span', 'res-free', t('res.memory.free', { size: gb(Math.max(0, m.limit - m.current)) })));
          mem.append(this.big(gb(m.used) + ' GB', t('res.memory.of', { limit: gb(m.limit) })),
            spark(hist.map((p) => ({ at: p.at, v: p.mem })), m.limit, '#8ec5f5'), stack, legend);
        }
        const d = u.disk;
        const home = this.section(t('res.home'), d && d.at ? t('res.home.measured', { when: measured(d.at) }) : '');
        if (d && d.at) {
          home.append(this.big(gb(d.total) + ' GB'));
          const table = element('table', 'res-folders');
          const largest = d.top[0]?.size || 1;
          for (const f of d.top) {
            const row = element('tr');
            const bars = element('td', 'res-folder-bar');
            bars.append(bar(f.size / largest, ''));
            row.append(element('td', 'res-folder', f.path), bars, element('td', 'res-size', gb(f.size) + ' GB'));
            table.append(row);
          }
          home.append(table);
        } else home.append(element('p', 'panel-meta', d?.measuring ? t('res.home.measuring') : t('res.home.none')));
        if (u.running) {
          const again = button('button-subtle', d?.measuring ? t('res.home.measuring') : t('res.home.again'), () => this.measure(again));
          again.disabled = !!d?.measuring;
          home.append(again);
        }
        if (u.running && u.gpu) {
          const g = u.gpu;
          const gpu = this.section(t('res.gpu'), t('res.gpu.wide'));
          gpu.dataset.level = level(g.used / g.total);
          gpu.append(this.big(gb(g.used) + ' GB', t('res.memory.of', { limit: gb(g.total) })), bar(g.used / g.total, level(g.used / g.total), 'res-bar res-bar-big'));
          if (g.noPerProcess) gpu.append(element('p', 'res-warn', t('res.gpu.wsl')));
        }
      }

      async measure(node) {
        node.disabled = true;
        try {
          await api('/api/resources/measure', { method: 'POST', body: JSON.stringify({ sandbox: this.sandbox.name }) });
          const u = this.store.get(this.sandbox.name);
          if (u) u.disk = { ...(u.disk || { total: 0, at: 0, top: [] }), measuring: true };
          this.render();
        } catch (error) {
          this.status.textContent = error.message;
          node.disabled = false;
          if (error.status === 401 || error.status === 403) onAuth();
        }
      }
    }

    // The sidebar's totals, against the PC.
    class Totals {
      constructor(root) {
        this.root = root;
        this.root.hidden = true;
      }

      update(store, running) {
        if (!store.loaded || store.settings.hide) { this.root.hidden = true; return; }
        const sum = totals(store, running);
        this.root.hidden = false;
        const line = (label, part, value) => {
          const row = element('div', 'res-total');
          row.append(element('span', '', label), bar(part.ratio, part.level), element('em', '', value));
          return row;
        };
        const rows = [element('h3', 'res-totals-head', t('res.totals', { count: sum.count })),
          line('CPU', sum.cpu, t('res.totals.cores', { used: sum.cpu.used.toFixed(1), total: sum.cpu.total || '?' })),
          line(t('res.memory'), sum.memory, gb(sum.memory.used) + ' / ' + (sum.memory.total ? gb(sum.memory.total) : '?') + ' GB')];
        if (sum.gpu) rows.push(line('GPU', sum.gpu, gb(sum.gpu.used) + ' / ' + gb(sum.gpu.total) + ' GB'));
        this.root.replaceChildren(...rows);
      }
    }

    // The subscriptions' usage under the totals: a row per service, its
    // 5-hour and weekly windows in columns, and below it a row per model's or
    // group's window (Fable's week), in the column of its length. The owner
    // picks what each column shows (usageParts), by default the share used and
    // the time until the reset over a bar: with a mark where an even pace would
    // be now (windows of a day or more), amber when the pace runs it out before
    // the reset. The title has all the numbers. A
    // click opens the history (openHistory); an older reading is dimmed, with
    // why in the title.
    const usages = []; // the sidebar's and the menu's, which show the same
    class Usage {
      constructor(root) {
        this.root = root;
        this.root.hidden = true;
        this.services = [];
        // Kept between updates, which would take the focus.
        const bind = window.IwatoI18n.bind;
        const title = element('h3', 'res-totals-head');
        bind(title, 'usage.title');
        this.form = element('div', 'usage-show');
        this.form.hidden = true;
        const open = button('usage-show-button', '', () => { this.form.hidden = !this.form.hidden; open.setAttribute('aria-expanded', String(!this.form.hidden)); });
        bind(open, 'usage.show');
        open.setAttribute('aria-expanded', 'false');
        this.form.append(element('span'), ...usageParts.map((part) => bind(element('span'), 'usage.show.' + part)));
        this.boxes = [];
        for (const column of ['5h', '7d']) {
          this.form.append(bind(element('span'), 'usage.window.' + column));
          for (const part of usageParts) {
            const label = element('label'), box = element('input');
            box.type = 'checkbox';
            label.append(box, bind(element('span'), 'usage.window.' + column), bind(element('span'), 'usage.show.' + part));
            box.addEventListener('change', () => {
              const columns = usageColumns();
              saveUsageColumns({ ...columns, [column]: usageParts.filter((p) => p === part ? box.checked : columns[column].includes(p)) });
              for (const u of usages) u.update(u.services);
            });
            this.form.append(label);
            this.boxes.push([column, part, box]);
          }
        }
        const head = element('div', 'usage-head');
        head.append(title, open);
        this.rows = element('div', 'usage-rows');
        this.root.append(head, this.form, this.rows);
        usages.push(this);
      }

      update(services, now = Date.now()) {
        this.services = services;
        this.root.hidden = !services.length;
        if (!services.length) return;
        const passed = (w) => w.resetsAt && Date.parse(w.resetsAt) <= now;
        const label = (w) => windowLabel(w);
        const time = (v) => window.IwatoI18n.date(v, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' });
        // A group's 5-hour and weekly lines (Gemini's Claude) say which is which.
        const line = (w, ws) => {
          const p = pace(w, now);
          const both = w.model && ws.some((x) => x !== w && x.model === w.model);
          let text = label(w) + (both ? ' ' + t(w.hours >= 24 ? 'usage.window.7d' : 'usage.window.5h') : '') + ' ' + (passed(w) ? '—' : Math.round(w.used) + '%');
          if (!passed(w) && p != null && w.hours >= 24) text += ' (' + t('usage.pace.even', { n: Math.round(p * 100) }) + ')';
          if (w.resetsAt) text += ' · ' + t('usage.reset.at', { time: time(w.resetsAt) });
          if (!passed(w) && w.forecast) text += '\n  ' + (w.forecast.fullAt ? t('usage.pace.full', { time: time(w.forecast.fullAt) }) : t('usage.pace.reset', { n: Math.round(w.forecast.atReset) }));
          return text;
        };
        const columns = usageColumns();
        for (const [column, part, box] of this.boxes) box.checked = columns[column].includes(part);
        const shown = ['5h', '7d'].filter((c) => columns[c].length);
        const cell = (w, parts) => {
          if (!w) return element('span');
          const both = element('span', 'usage-full'), numbers = element('span', 'usage-numbers');
          if (parts.includes('used')) numbers.append(element('span', '', passed(w) ? '—' : Math.round(w.used) + '%'));
          if (parts.includes('left') && w.resetsAt && !passed(w)) numbers.append(element('small', '', roughly((Date.parse(w.resetsAt) - now) / 3600e3)));
          if (parts.includes('used') || parts.includes('left')) both.append(numbers);
          if (parts.includes('bar')) both.append(barOf(w));
          return both;
        };
        const barOf = (w) => {
          if (passed(w)) return bar(0, '', 'res-bar usage-bar');
          const b = bar(w.used / 100, level(w.used / 100) || (w.forecast?.fullAt ? 'warn' : ''), 'res-bar usage-bar');
          const p = pace(w, now);
          if (p != null && w.hours >= 24) {
            const mark = element('span', 'usage-pace');
            mark.style.left = (p * 100).toFixed(1) + '%';
            b.append(mark);
          }
          return b;
        };
        const head = element('div', 'usage-row usage-columns');
        head.append(element('span'), ...shown.map((c) => element('span', '', t('usage.window.' + c))));
        const rows = [head];
        for (const s of services) {
          const stale = s.code || (s.at && now - Date.parse(s.at) > 15 * 60e3);
          const why = !stale ? '' : (s.at ? t('usage.stale', { ago: window.IwatoFiles.ago(s.at, now) }) : '') + (s.code ? (s.at ? ' · ' : '') + t('usage.code.' + s.code, { cli: s.cli }) : '');
          const title = [s.name, ...s.windows.map((w) => line(w, s.windows)), why, t('usage.open')].filter(Boolean).join('\n');
          const row = (name, five, week, sub) => {
            const windows = { '5h': five, '7d': week }, w = shown.map((c) => windows[c]).find(Boolean);
            const r = element('button', 'usage-row usage-service' + (sub ? ' usage-sub' : ''));
            r.type = 'button';
            r.classList.toggle('usage-stale', !!stale);
            r.title = title;
            r.setAttribute('aria-haspopup', 'dialog');
            r.append(element('strong', '', name), ...shown.map((c) => cell(windows[c], columns[c])));
            r.addEventListener('click', () => openHistory(s, w));
            return r;
          };
          const five = s.windows.find((w) => !w.model && /^\d+h$/.test(w.kind)) || null, week = s.windows.find((w) => w.kind === '7d') || null;
          rows.push(row(s.name, five, week, false));
          // A model's or group's windows share a row (Gemini's Claude and GPT models: 5 hours and the week).
          const subs = s.windows.filter((w) => /^(5h|7d)-/.test(w.kind));
          for (const key of new Set(subs.map((w) => w.model || w.kind))) {
            const own = subs.filter((w) => (w.model || w.kind) === key);
            const f = own.find((w) => w.kind.startsWith('5h')) || null, k = own.find((w) => w.kind.startsWith('7d')) || null;
            if (shown.some((c) => c === '5h' ? f : k)) rows.push(row(label(f || k), f, k, true));
          }
        }
        this.root.classList.toggle('usage-one', shown.length === 1);
        this.rows.replaceChildren(...(shown.length ? rows : []));
      }
    }

    function windowLabel(w) {
      return w.model || (window.IwatoI18n.has('usage.window.' + w.kind) ? t('usage.window.' + w.kind) : w.kind);
    }

    // openHistory: a dialog with a tab per window of the service, the
    // window's readings, the previous window's (for windows of a day or
    // more) and where the current pace leads.
    async function openHistory(s, first) {
      const dialog = element('section', 'banner banner-pair confirm-panel usage-dialog');
      dialog.setAttribute('role', 'dialog');
      dialog.setAttribute('aria-modal', 'true');
      dialog.setAttribute('aria-label', t('usage.history.title', { name: s.name }));
      const inner = element('div', 'login-body usage-body');
      dialog.append(inner);
      const opener = document.activeElement;
      const close = () => {
        document.removeEventListener('keydown', onKey, true);
        dialog.remove();
        if (opener?.isConnected) opener.focus({ preventScroll: true });
      };
      const onKey = (event) => { if (event.key === 'Escape') { event.preventDefault(); close(); } };
      document.addEventListener('keydown', onKey, true);
      dialog.addEventListener('click', (event) => { if (event.target === dialog) close(); });
      (document.body || document.documentElement).append(dialog);
      const head = element('div', 'usage-dialog-head');
      const closeButton = button('button-subtle', t('common.close'), close);
      head.append(element('h3', 'guide-title', s.name), closeButton);
      const body = element('div', 'usage-dialog-main');
      body.append(element('p', 'panel-meta', t('usage.history.loading')));
      inner.append(head, body);
      closeButton.focus({ preventScroll: true });
      let history = [];
      try {
        history = historyView(await api('/api/usage/history?service=' + encodeURIComponent(s.service)));
      } catch (error) {
        if (error.status === 401 || error.status === 403) { close(); onAuth?.(); return; }
        body.replaceChildren(element('p', 'guide-error', t('usage.history.failed', { message: error.message || String(error) })));
        return;
      }
      const windows = s.windows.filter((w) => w.hours);
      let index = Math.max(0, windows.indexOf(first));
      const draw = () => {
        const w = windows[index];
        const tabs = element('div', 'usage-tabs');
        tabs.setAttribute('role', 'tablist');
        windows.forEach((x, i) => {
          const b = element('button', 'usage-tab', windowLabel(x) + (x.model ? ' ' + t(x.kind.startsWith('5h') ? 'usage.window.5h' : 'usage.window.7d') : ''));
          b.type = 'button';
          b.setAttribute('role', 'tab');
          b.setAttribute('aria-selected', String(i === index));
          b.addEventListener('click', () => { index = i; draw(); body.querySelector('[aria-selected=true]')?.focus({ preventScroll: true }); });
          tabs.append(b);
        });
        const points = history.find((h) => h.kind === w.kind && h.model === w.model)?.points || [];
        body.replaceChildren(...(windows.length > 1 ? [tabs] : []), ...windowView(s, w, points));
      };
      if (!windows.length) { body.replaceChildren(element('p', 'panel-meta', t('usage.history.none'))); return; }
      draw();
    }

    // windowView: the verdict, the chart, its legend and the numbers.
    function windowView(s, w, points) {
      const now = Date.now(), H = 3600e3;
      const time = (v) => window.IwatoI18n.date(v, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' });
      const reset = Date.parse(w.resetsAt), start = reset - w.hours * H;
      const at = Date.parse(s.at) || now;
      const f = w.forecast;
      const out = [];
      const verdict = element('div', 'usage-verdict');
      const full = f && f.fullAt ? Date.parse(f.fullAt) : null;
      verdict.dataset.level = level(w.used / 100) || (full ? 'warn' : 'ok');
      if (!w.resetsAt || reset <= now) verdict.append(element('strong', '', t('usage.history.reset')));
      else if (full) verdict.append(element('strong', '', t('usage.pace.full', { time: time(full) })), element('span', '', t('usage.history.before', { left: duration((reset - full) / H) })));
      else if (f) verdict.append(element('strong', '', t('usage.pace.reset', { n: Math.round(f.atReset) })));
      else verdict.append(element('strong', '', Math.round(w.used) + '%'));
      out.push(verdict);
      if (w.resetsAt && reset > now) out.push(chart(w, points, start, at, full));
      const stats = element('dl', 'usage-stats');
      const stat = (key, value, note) => {
        const d = element('div', 'usage-stat');
        const dd = element('dd', '', value);
        if (note) dd.append(element('small', '', note));
        d.append(element('dt', '', t(key)), dd);
        stats.append(d);
      };
      const p = pace(w, now);
      stat('usage.history.now', Math.round(w.used) + '%', p != null && w.hours >= 24 ? t('usage.pace.even', { n: Math.round(p * 100) }) : '');
      if (w.resetsAt && reset > now) stat('usage.history.left', duration((reset - now) / H), time(reset));
      if (f && reset > at) {
        const rate = (f.atReset - w.used) / ((reset - at) / H);
        stat('usage.history.rate', w.hours > 24 ? t('usage.history.perDay', { n: (rate * 24).toFixed(1) }) : t('usage.history.perHour', { n: rate.toFixed(1) }), t(w.hours > 24 ? 'usage.history.rateDay' : 'usage.history.rateHour'));
      }
      out.push(stats);
      if (s.code || (s.at && now - Date.parse(s.at) > 15 * 60e3)) out.push(element('p', 'panel-meta', (s.at ? t('usage.stale', { ago: window.IwatoFiles.ago(s.at, now) }) : '') + (s.code ? ' · ' + t('usage.code.' + s.code, { cli: s.cli }) : '')));
      out.push(element('p', 'panel-meta', t('usage.history.note')));
      return out;
    }

    // chart: the window's readings, the previous window's (shifted onto
    // this one), an even pace, and the forecast as a dashed line to the
    // reset or to 100%.
    function chart(w, points, start, at, full) {
      const ns = 'http://www.w3.org/2000/svg', H = 3600e3, len = w.hours * H;
      const svgEl = (tag, attrs) => { const n = document.createElementNS(ns, tag); for (const k in attrs) n.setAttribute(k, attrs[k]); return n; };
      // Narrower on a phone, so the labels stay readable.
      const W = window.innerWidth < 720 ? 360 : 600, HH = W < 600 ? 200 : 220, L = 36, R = 12, T = 14, B = 24;
      const x = (ms) => L + (ms - start) / len * (W - L - R), y = (v) => T + (1 - Math.min(v, 110) / 110) * (HH - T - B);
      const svg = svgEl('svg', { class: 'usage-chart', viewBox: `0 0 ${W} ${HH}`, role: 'img', 'aria-label': t('usage.history.chart') });
      for (const v of [0, 50, 100]) {
        svg.append(svgEl('line', { class: v === 100 ? 'usage-chart-limit' : 'usage-chart-grid', x1: L, x2: W - R, y1: y(v), y2: y(v) }));
        const label = svgEl('text', { x: L - 6, y: y(v) + 3, 'text-anchor': 'end' });
        label.textContent = v + '%';
        svg.append(label);
      }
      const week = w.hours >= 48;
      const step = week ? 24 : Math.max(1, Math.ceil(w.hours / 6));
      for (let h = 0; h <= w.hours; h += step) {
        svg.append(svgEl('line', { class: 'usage-chart-grid', x1: x(start + h * H), x2: x(start + h * H), y1: T, y2: HH - B }));
        if (week && h + step > w.hours) break;
        const label = svgEl('text', { x: x(start + (week ? h + step / 2 : h) * H), y: HH - 7, 'text-anchor': week || (h > 0 && h + step <= w.hours) ? 'middle' : h ? 'end' : 'start' });
        label.textContent = window.IwatoI18n.date(start + (week ? h + step / 2 : h) * H, week ? { month: 'numeric', day: 'numeric' } : { hour: '2-digit', minute: '2-digit' });
        svg.append(label);
      }
      const path = (pts) => pts.map(([ms, v], i) => (i ? 'L' : 'M') + x(ms).toFixed(1) + ' ' + y(v).toFixed(1)).join(' ');
      // A reading holds until the next one: steps, not slopes.
      const steps = (pts) => pts.flatMap((p, i) => i ? [[p[0], pts[i - 1][1]], p] : [p]);
      // A reading belongs to the window of its reset (Codex's moves by seconds).
      const near = (a, b) => Math.abs(a - b) < H;
      const prev = points.filter(([ms, , r]) => near(r, start) && ms >= start - len).map(([ms, v]) => [ms + len, v]);
      const cur = points.filter(([ms, , r]) => near(r, start + len) && ms >= start && ms <= at).map(([ms, v]) => [ms, v]);
      cur.unshift([start, 0]);
      cur.push([at, w.used]);
      if (w.hours >= 24 && prev.length) svg.append(svgEl('path', { class: 'usage-chart-prev', d: path(steps([[start, 0], ...prev])) }));
      if (w.hours >= 24) svg.append(svgEl('path', { class: 'usage-chart-even', d: path([[start, 0], [start + len, 100]]) }));
      const line = steps(cur);
      svg.append(svgEl('path', { class: 'usage-chart-area', d: path(line) + ` L${x(at).toFixed(1)} ${y(0)} L${x(start)} ${y(0)} Z` }));
      svg.append(svgEl('path', { class: 'usage-chart-line', d: path(line) }));
      if (w.forecast) {
        const end = full ? [full, 100] : [start + len, w.forecast.atReset];
        svg.append(svgEl('path', { class: 'usage-chart-forecast' + (full ? ' warn' : ''), d: path([[at, w.used], end]) }));
        if (full) svg.append(svgEl('circle', { class: 'usage-chart-full', cx: x(full), cy: y(100), r: 4 }));
      }
      svg.append(svgEl('line', { class: 'usage-chart-now', x1: x(at), x2: x(at), y1: T, y2: HH - B }));
      svg.append(svgEl('circle', { class: 'usage-chart-dot', cx: x(at), cy: y(w.used), r: 3.5 }));
      const box = element('div', 'usage-chart-box');
      box.append(svg);
      const legend = element('div', 'usage-legend');
      const item = (cls, key) => { const sp = element('span'); sp.append(element('i', cls), t(key)); legend.append(sp); };
      item('usage-key-line', 'usage.history.used');
      if (w.forecast) item('usage-key-forecast' + (full ? ' warn' : ''), 'usage.history.forecast');
      if (w.hours >= 24) item('usage-key-even', 'usage.history.even');
      if (w.hours >= 24 && prev.length) item('usage-key-prev', 'usage.history.prev');
      box.append(legend);
      return box;
    }

    // The settings' section: show or hide.
    class Settings {
      constructor(onChange) {
        this.onChange = onChange;
        this.root = element('div', 'res-settings');
        this.title = element('h4', 'files-head', t('res.settings.title'));
        const label = element('label', 'scope-choice');
        this.show = element('input');
        this.show.type = 'checkbox';
        this.show.addEventListener('change', () => this.save());
        label.append(this.show, element('span', '', t('res.settings.show')));
        this.status = element('p', 'panel-meta');
        this.status.setAttribute('role', 'status');
        this.root.append(this.title, label, this.status);
      }

      async refresh() {
        try { this.render(settingsView(await api('/api/resources/settings'))); } catch (error) {
          this.status.textContent = error.message;
          if (error.status === 401 || error.status === 403) onAuth();
        }
      }

      render(s) {
        this.saved = s;
        this.show.checked = !s.hide;
      }

      async save() {
        const s = { hide: !this.show.checked };
        this.status.textContent = '';
        try {
          await api('/api/resources/settings', { method: 'POST', body: JSON.stringify(s) });
          this.saved = s;
          this.status.textContent = t('res.settings.saved');
          this.onChange(s);
        } catch (error) {
          this.status.textContent = t('res.settings.failed', { message: error.message });
          if (this.saved) this.render(this.saved);
          if (error.status === 401 || error.status === 403) onAuth();
        }
      }
    }

    return { Row, Panel, Totals, Usage, Settings };
  }

  window.IwatoResources = { Store, headerMetrics, totals, level, measured, settingsView, subscriptionView, historyView, windowHours, pace, make };
})();
