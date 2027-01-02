// The rented workers (workers_api.go, ADR 0053): the places to rent from, in
// the settings, and a sandbox's budget and workers, in its Resources tab.
(() => {
  'use strict';

  const t = (key, params) => window.IwatoI18n.t(key, params);
  const text = (v, max) => typeof v === 'string' ? v.slice(0, max) : '';
  const num = (v) => typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : 0;
  const NAMES = { runpod: 'RunPod', vast: 'Vast.ai', modal: 'Modal' };
  const STATES = ['preparing', 'ready', 'ending'];

  function make({ element, button, api, askConfirm, onAuth }) {
    const bind = (node, key, params) => window.IwatoI18n.bind(node, key, params);
    const statusLine = () => {
      const p = element('p', 'panel-meta');
      p.setAttribute('role', 'status');
      return p;
    };
    // run does one thing at a time and says how it ended.
    async function run(section, f) {
      if (section.busy) return;
      section.busy = true;
      try {
        await f();
      } catch (error) {
        section.status.textContent = t('workers.failed', { message: error.message });
        if (error.status === 401 || error.status === 403) onAuth();
      } finally {
        section.busy = false;
      }
    }

    class SourceSection {
      constructor() {
        this.root = element('div', 'worker-settings');
        this.root.hidden = true;
        this.list = element('div', 'volume-list');
        this.status = statusLine();
        this.root.append(bind(element('h4', 'files-head'), 'workers.title'), bind(element('p', 'panel-meta'), 'workers.note'), this.list, this.status);
      }

      async refresh() {
        try {
          const data = await api('/api/worker-sources');
          this.sources = (Array.isArray(data?.sources) ? data.sources : []).filter((s) => s && NAMES[s.name]).map((s) => ({ name: s.name, set: s.set === true }));
          this.root.hidden = false;
          this.render();
        } catch (error) {
          this.root.hidden = error.status === 501;
          this.status.textContent = t('workers.failed', { message: error.message });
          if (error.status === 401 || error.status === 403) onAuth();
        }
      }

      render() {
        this.list.replaceChildren(...this.sources.map((s) => {
          const name = NAMES[s.name], row = element('form', 'volume-row worker-source');
          const info = element('div', 'volume-info');
          info.append(element('span', 'volume-path', name), bind(element('span', 'panel-meta'), s.set ? 'workers.set' : 'workers.unset'));
          row.append(info);
          const input = element('input', 'text-input');
          input.type = 'password';
          input.autocomplete = 'off';
          input.setAttribute('aria-label', t('workers.key', { name }));
          input.placeholder = s.name === 'modal' ? 'ak-…:as-…' : t(s.set ? 'workers.key.new' : 'workers.key', { name });
          const save = bind(element('button', 'button button-primary'), 'workers.save');
          save.type = 'submit';
          row.append(input, save);
          if (s.set) row.append(bind(button('button-disconnect', '', () => this.remove(s.name)), 'workers.remove'));
          row.addEventListener('submit', (event) => {
            event.preventDefault();
            // Modal shows its token as a command with the two parts.
            const parts = s.name === 'modal' && [/\bak-\w+/, /\bas-\w+/].map((part) => input.value.match(part)?.[0]);
            const key = parts && parts.every(Boolean) ? parts.join(':') : input.value.trim();
            if (key) this.send(s.name, key);
          });
          return row;
        }));
      }

      send(source, key) {
        return run(this, async () => {
          this.status.textContent = t('workers.saving');
          await api('/api/worker-sources', { method: 'POST', body: JSON.stringify({ source, key }), timeoutMs: 40000 });
          this.status.textContent = t('workers.saved');
          await this.refresh();
        });
      }

      async remove(source) {
        const name = NAMES[source];
        if (await askConfirm(t('workers.remove.confirm', { name }), { ok: t('workers.remove'), danger: true })) await this.send(source, '');
      }
    }

    class BudgetSection {
      constructor(sandbox) {
        this.path = '/api/sandboxes/' + encodeURIComponent(sandbox.name) + '/workers';
        this.root = element('section', 'worker-budget');
        this.root.hidden = true;
        this.form = element('form', 'worker-budget-form');
        this.inputs = {};
        this.money = {};
        this.amounts = element('div', 'worker-amounts');
        this.form.append(this.amounts);
        for (const [key, max, step, value] of [['workers', 20, 1, 1], ['hours', 720, 'any', 4]]) this.form.append(this.field('workers.budget.' + key, {}, max, step, value, this.inputs, key));
        this.submit = bind(element('button', 'button button-primary'), 'workers.budget.submit');
        this.submit.type = 'submit';
        this.drop = bind(button('button button-subtle', '', () => this.save(true)), 'workers.budget.remove');
        this.form.append(this.submit, this.drop);
        this.form.addEventListener('submit', (event) => { event.preventDefault(); this.save(); });
        this.noSource = bind(element('p', 'panel-meta'), 'workers.budget.noSource');
        // The form's first numbers would look like a budget that is set.
        this.unset = element('div', 'worker-unset');
        this.ask = bind(button('button button-subtle', '', () => {
          this.asked = true;
          this.show();
          this.amounts.querySelector('input').focus();
        }), 'workers.budget.set');
        this.unset.append(bind(element('p', 'worker-left'), 'workers.budget.unset'), this.ask);
        this.trial = bind(element('p', 'worker-trial'), 'workers.budget.trial');
        this.unset.hidden = this.trial.hidden = this.form.hidden = this.noSource.hidden = true;
        this.left = element('p', 'worker-left');
        this.list = element('div', 'volume-list');
        this.status = statusLine();
        this.root.append(bind(element('h4', 'files-head'), 'workers.budget.title'), bind(element('p', 'panel-meta'), 'workers.budget.note'), this.noSource, this.unset, this.trial, this.form, this.left, this.list, this.status);
      }

      field(label, params, max, step, value, inputs, key) {
        const field = element('label', 'worker-budget-field'), input = element('input', 'text-input');
        Object.assign(input, { type: 'number', min: '0', max: String(max), step: String(step), required: true, value: String(value) });
        field.append(bind(element('span'), label, params), input);
        inputs[key] = input;
        return field;
      }

      // Goes on while the section is shown: a worker takes minutes to be ready.
      async refresh() {
        clearTimeout(this.timer);
        try {
          this.take(await api(this.path));
          this.timer = setTimeout(() => { if (this.root.offsetParent) this.refresh(); }, 10000);
        } catch (error) {
          this.root.hidden = error.status === 501;
          this.status.textContent = t('workers.failed', { message: error.message });
          if (error.status === 401 || error.status === 403) onAuth();
        }
      }

      take(data) {
        const b = data?.budget;
        this.root.hidden = false;
        const sources = (Array.isArray(data?.sources) ? data.sources : []).filter((s) => s && NAMES[s.name]);
        this.sources = sources.length > 0;
        this.noSource.hidden = this.sources;
        // What is being typed stays.
        const typing = this.form.contains(document.activeElement);
        if (sources.map((s) => s.name).join() !== Object.keys(this.money).join()) {
          const typed = this.money;
          this.money = {};
          this.amounts.replaceChildren(...sources.map((s) => {
            const field = this.field('workers.budget.dollars', { source: NAMES[s.name] }, 10000, 'any', typed[s.name]?.value ?? num(s.dollars), this.money, s.name);
            field.append(element('span', 'worker-left'));
            return field;
          }));
        }
        this.budget = Boolean(b);
        this.show();
        if (b && !typing) {
          for (const [key, input] of Object.entries(this.inputs)) input.value = String(num(b[key]));
          for (const s of sources) this.money[s.name].value = String(num(s.dollars));
        }
        const left = (key, of) => t(key, { left: of.reduce((sum, s) => sum + num(s.left), 0).toFixed(2), spent: of.reduce((sum, s) => sum + num(s.spent), 0).toFixed(2) });
        for (const s of sources) this.money[s.name].nextSibling.textContent = b ? left('workers.budget.left', [s]) : '';
        this.left.textContent = b && sources.length > 1 ? left('workers.budget.all', sources) : '';
        this.list.replaceChildren(...(Array.isArray(data?.workers) ? data.workers : []).slice(0, 50).map((w) => this.row(w)));
      }

      show() {
        this.unset.hidden = this.budget || !this.sources;
        this.ask.hidden = this.asked === true;
        this.drop.hidden = !this.budget;
        this.form.hidden = !this.budget && !(this.asked && this.sources);
        this.trial.hidden = this.budget || this.form.hidden;
      }

      row(w) {
        const name = text(w.name, 40), state = STATES.includes(w.state) ? w.state : 'preparing';
        const row = element('div', 'volume-row'), info = element('div', 'volume-info');
        const gpus = num(w.gpus);
        const spec = [gpus ? t('workers.spec.gpu', { gpu: text(w.gpu, 60), gpus }) : '', num(w.cpus) ? t('workers.spec.cpu', { cpus: num(w.cpus), memory: num(w.memoryGiB) }) : ''].filter(Boolean).join(' · ');
        const ends = Number.isFinite(Date.parse(w.ends)) ? window.IwatoI18n.date(w.ends, { dateStyle: 'medium', timeStyle: 'short' }) : '—';
        info.append(element('span', 'volume-path', name + ' — ' + t('workers.state.' + state)),
          element('span', 'panel-meta', t('workers.row.meta', { spec, source: NAMES[w.source] || text(w.source, 20), hourly: num(w.hourly).toFixed(2), ends })));
        row.append(info);
        if (state !== 'ending') row.append(bind(button('button-disconnect', '', () => this.giveBack(name)), 'workers.return'));
        return row;
      }

      // The machines that are rented go on to their end.
      save(remove = false) {
        return run(this, async () => {
          const values = (inputs) => Object.fromEntries(Object.entries(inputs).map(([key, input]) => [key, remove ? 0 : Number(input.value)]));
          const body = { ...values(this.inputs), dollars: values(this.money) };
          this.submit.focus();
          const data = await api(this.path + '/budget', { method: 'POST', body: JSON.stringify(body) });
          this.asked = false;
          this.take(data);
          this.status.textContent = t(this.budget ? 'workers.budget.saved' : 'workers.budget.removed');
        });
      }

      async giveBack(name) {
        if (!await askConfirm(t('workers.return.confirm', { name }), { ok: t('workers.return'), danger: true })) return;
        await run(this, async () => {
          this.status.textContent = '';
          this.take(await api(this.path + '/return', { method: 'POST', body: JSON.stringify({ name }), timeoutMs: 60000 }));
        });
      }
    }

    return { SourceSection, BudgetSection };
  }

  window.IwatoWorkers = { make };
})();
