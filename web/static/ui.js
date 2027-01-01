// Shared by the dashboard and the customer portal.
// Everything from the API is added as text, never as HTML.
export const $ = s => document.querySelector(s);
export const dlg = $('#dialog'), toastEl = $('#toast');

export function h(tag, props, ...kids) {
  const [name, ...cls] = tag.split('.');
  const el = document.createElement(name);
  if (cls.length) el.className = cls.join(' ');
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'value') el.value = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...kids.flat(9).filter(x => x !== null && x !== undefined && x !== false));
  return el;
}

let toastTimer;
export function toast(msg) {
  toastEl.textContent = msg; toastEl.classList.add('on');
  clearTimeout(toastTimer); toastTimer = setTimeout(() => toastEl.classList.remove('on'), 3500);
}
export async function run(btn, fn, done) {
  btn.disabled = true;
  try { await fn(); if (done) toast(done); await hooks.render(); } catch (e) { toast(e.message); } finally { btn.disabled = false; }
}
export function ago(t) {
  const s = Math.round((Date.now() - new Date(t)) / 1000);
  if (s < 0) { const f = -s; return 'in ' + (f < 90 ? f + ' s' : f < 5400 ? Math.round(f / 60) + ' min' : Math.round(f / 3600) + ' h'); }
  return s < 5 ? 'just now' : s < 90 ? s + ' s ago' : s < 5400 ? Math.round(s / 60) + ' min ago' : s < 129600 ? Math.round(s / 3600) + ' h ago' : Math.round(s / 86400) + ' days ago';
}
export const when = t => h('time', { datetime: t, title: new Date(t).toLocaleString() }, ago(t));
export const clock = t => new Date(t).toLocaleTimeString();
export const btn = (label, onclick, cls = '') => h('button.btn' + cls, { type: 'button', onclick }, label);
export const copyRow = text => h('div.copy', null, h('code', null, text), btn('Copy', async () => {
  try { await navigator.clipboard.writeText(text); toast('Copied'); } catch { toast('Copying is blocked here. Select the text instead.'); }
}));

// --- dialogs ---
let ids = 0;
export function field(f) {
  const id = 'f' + ++ids;
  let input;
  if (f.type === 'select') input = h('select', { id, name: f.name, onchange: f.onchange }, f.options.map(([v, t]) => h('option', { value: v, selected: v === f.value }, t)));
  else if (f.type === 'textarea') input = h('textarea', { id, name: f.name, value: f.value, required: f.required, spellcheck: 'false' });
  else input = h('input', { id, name: f.name, type: f.type || 'text', value: f.type === 'checkbox' ? undefined : f.value, checked: f.type === 'checkbox' && f.value, required: f.required, min: f.min, max: f.max, placeholder: f.placeholder, autocomplete: 'off' });
  return h('div.f', { 'data-f': f.name }, f.type === 'checkbox' ? h('div.check', null, input, h('label', { for: id }, f.label)) : [h('label', { for: id }, f.label), input], f.hint && h('div.hint', null, f.hint));
}
export function open(...kids) { dlg.replaceChildren(...kids.flat()); if (!dlg.open) dlg.showModal(); }
export const close = () => dlg.close();
// Dialogs can show secrets, so don't leave them in the page.
dlg.addEventListener('close', () => { if (!dlg.open) dlg.replaceChildren(); });
export function formDialog(title, fields, action, submit) {
  const err = h('p.err', { role: 'alert', hidden: true });
  const go = h('button.btn.main', { type: 'submit' }, action);
  const form = h('form', {
    onsubmit: async e => {
      e.preventDefault(); err.hidden = true; go.disabled = true;
      const v = {};
      for (const el of form.elements) if (el.name && !el.closest('[hidden]')) v[el.name] = el.type === 'checkbox' ? el.checked : el.type === 'number' ? Number(el.value) : el.value.trim();
      try { await submit(v); } catch (x) { err.textContent = x.message; err.hidden = false; } finally { go.disabled = false; }
    }
  }, fields.map(field), err, h('div.acts', null, btn('Cancel', close), go));
  open(h('h2', null, title), form);
  return form;
}
export function confirmDialog(title, text, action, fn) {
  const err = h('p.err', { role: 'alert', hidden: true });
  open(h('h2', null, title), h('p', null, text), err, h('div.acts', null, btn('Cancel', close), btn(action, async () => {
    try { await fn(); close(); await hooks.render(); } catch (e) { err.textContent = e.message; err.hidden = false; }
  }, '.danger')));
}
export function summary(d = {}) {
  const parts = [['failed', 'failed', 'bad'], ['pending', 'waiting', 'wait'], ['delivering', 'sending', 'wait'], ['succeeded', 'delivered', 'good']].filter(([k]) => d[k]).map(([k, t, c]) => h('span.' + c, null, `${d[k]} ${t}`));
  return h('span', null, parts.length ? parts.flatMap((p, i) => i ? [', ', p] : [p]) : h('span.soft', null, 'No deliveries'));
}
export function track(ev, d, attempts, ep) {
  const stop = (cls, title, sub, extra) => h('li.' + cls, null, h('b', null, title), sub, extra && h('div.soft', null, extra));
  const stops = [stop('s-start', ev.source_id ? 'Received' : 'Sent', clock(ev.received_at))];
  attempts.forEach((a, i) => {
    const good = a.status_code >= 200 && a.status_code < 300;
    stops.push(stop(good ? 's-good' : 's-bad', good ? 'Accepted' : 'Attempt ' + (i + 1) + ' failed', clock(a.at), `${a.status_code || 'No answer'}, ${a.duration_ms} ms`));
  });
  if (d.status === 'pending') stops.push(ep?.status === 'paused' ? stop('s-wait', 'Waiting', 'Endpoint is paused') : stop('s-wait', attempts.length ? 'Next attempt' : 'Queued', ago(ep?.held_until && ep.held_until > d.next_attempt_at ? ep.held_until : d.next_attempt_at)));
  if (d.status === 'delivering') stops.push(stop('s-wait', 'Sending now', ''));
  if (d.status === 'failed') stops.push(stop('s-bad', 'Gave up', `after ${d.attempts} attempts`));
  if (d.confirmed_at) stops.push(stop('s-good', 'Processed', clock(d.confirmed_at)));
  else if (d.status === 'succeeded' && d.confirm_by) stops.push(new Date(d.confirm_by) > new Date() ? stop('s-wait', 'Awaiting confirmation', 'due ' + ago(d.confirm_by)) : stop('s-bad', 'Never confirmed', 'due ' + ago(d.confirm_by)));
  return h('ol.track', null, stops);
}

// The page sets render, which redraws it after an action.
export const hooks = { render() {} };
