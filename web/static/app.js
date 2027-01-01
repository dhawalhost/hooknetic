// Everything from the API is added as text, never as HTML.
const $ = s => document.querySelector(s);
const app = $('#app'), dlg = $('#dialog'), toastEl = $('#toast');

function h(tag, props, ...kids) {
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

let key = sessionStorage.getItem('hk') || '';
let names = { endpoints: {}, sources: {} };

async function api(method, path, body, token = key) {
  let res;
  try {
    res = await fetch(path, { method, headers: { Authorization: 'Bearer ' + token }, body: body && JSON.stringify(body) });
  } catch { throw new Error("Can't reach Hookento. Check that the service is running."); }
  const data = await res.json().catch(() => ({}));
  if (res.status === 401 && token === key && key) { signOut(); throw new Error('That API key no longer works. Sign in again.'); }
  if (!res.ok) throw new Error(data.error || 'Request failed with status ' + res.status);
  return data;
}

let toastTimer;
function toast(msg) {
  toastEl.textContent = msg; toastEl.classList.add('on');
  clearTimeout(toastTimer); toastTimer = setTimeout(() => toastEl.classList.remove('on'), 3500);
}
async function run(btn, fn, done) {
  btn.disabled = true;
  try { await fn(); if (done) toast(done); await render(); } catch (e) { toast(e.message); } finally { btn.disabled = false; }
}
function signOut() { sessionStorage.removeItem('hk'); key = ''; if (dlg.open) dlg.close(); login(); }

function ago(t) {
  const s = Math.round((Date.now() - new Date(t)) / 1000);
  if (s < 0) { const f = -s; return 'in ' + (f < 90 ? f + ' s' : f < 5400 ? Math.round(f / 60) + ' min' : Math.round(f / 3600) + ' h'); }
  return s < 5 ? 'just now' : s < 90 ? s + ' s ago' : s < 5400 ? Math.round(s / 60) + ' min ago' : s < 129600 ? Math.round(s / 3600) + ' h ago' : Math.round(s / 86400) + ' days ago';
}
const when = t => h('time', { datetime: t, title: new Date(t).toLocaleString() }, ago(t));
const clock = t => new Date(t).toLocaleTimeString();
const btn = (label, onclick, cls = '') => h('button.btn' + cls, { type: 'button', onclick }, label);
const copyRow = text => h('div.copy', null, h('code', null, text), btn('Copy', async () => {
  try { await navigator.clipboard.writeText(text); toast('Copied'); } catch { toast('Copying is blocked here. Select the text instead.'); }
}));

// --- dialogs ---
let ids = 0;
function field(f) {
  const id = 'f' + ++ids;
  let input;
  if (f.type === 'select') input = h('select', { id, name: f.name, onchange: f.onchange }, f.options.map(([v, t]) => h('option', { value: v, selected: v === f.value }, t)));
  else if (f.type === 'textarea') input = h('textarea', { id, name: f.name, value: f.value, required: f.required, spellcheck: 'false' });
  else input = h('input', { id, name: f.name, type: f.type || 'text', value: f.type === 'checkbox' ? undefined : f.value, checked: f.type === 'checkbox' && f.value, required: f.required, min: f.min, max: f.max, placeholder: f.placeholder, autocomplete: 'off' });
  return h('div.f', { 'data-f': f.name }, f.type === 'checkbox' ? h('div.check', null, input, h('label', { for: id }, f.label)) : [h('label', { for: id }, f.label), input], f.hint && h('div.hint', null, f.hint));
}
function open(...kids) { dlg.replaceChildren(...kids.flat()); if (!dlg.open) dlg.showModal(); }
const close = () => dlg.close();
// Dialogs can show secrets, so don't leave them in the page.
dlg.addEventListener('close', () => { if (!dlg.open) dlg.replaceChildren(); });
function formDialog(title, fields, action, submit) {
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
function confirmDialog(title, text, action, fn) {
  const err = h('p.err', { role: 'alert', hidden: true });
  open(h('h2', null, title), h('p', null, text), err, h('div.acts', null, btn('Cancel', close), btn(action, async () => {
    try { await fn(); close(); await render(); } catch (e) { err.textContent = e.message; err.hidden = false; }
  }, '.danger')));
}
const list = s => s.split(',').map(x => x.trim()).filter(Boolean);
function parseFilter(s) {
  const out = {};
  for (const line of s.split('\n').map(x => x.trim()).filter(Boolean)) {
    const i = line.indexOf('=');
    if (i < 1) throw new Error('Write each filter as path = value, for example data.currency = INR, USD');
    out[line.slice(0, i).trim()] = list(line.slice(i + 1));
  }
  return out;
}

// --- sign in ---
function login() {
  const err = h('p.err', { role: 'alert', hidden: true });
  const attempt = fn => async e => { e.preventDefault(); err.hidden = true; try { await fn(new FormData(e.target)); } catch (x) { err.textContent = x.message; err.hidden = false; } };
  const enter = k => { key = k; sessionStorage.setItem('hk', k); render(); };
  app.replaceChildren(h('div.login', null,
    h('div.brand', null, h('img', { src: '/assets/icon.svg', alt: '' }), 'Hookento'), err,
    h('form', { onsubmit: attempt(async f => { const k = f.get('key').trim(); await api('GET', '/v1/stats', null, k); enter(k); }) },
      field({ name: 'key', label: 'Project API key', type: 'password', required: true, hint: 'Starts with hk_. It is forgotten when you close this tab.' }),
      h('button.btn.main', { type: 'submit' }, 'Open project')),
    h('details', null, h('summary', null, 'Create a new project'),
      h('form', {
        onsubmit: attempt(async f => {
          const p = await api('POST', '/admin/projects', { name: f.get('name').trim() }, f.get('admin').trim());
          open(h('h2', null, 'Save your API key'), h('p', null, 'This is the only time it is shown. You need it to sign in and to call the API.'), copyRow(p.api_key),
            h('div.acts', null, btn('I saved it, open project', () => { close(); enter(p.api_key); }, '.main')));
        })
      }, field({ name: 'name', label: 'Project name', required: true }),
        field({ name: 'admin', label: 'Admin token', type: 'password', required: true, hint: 'The HOOKENTO_ADMIN_TOKEN value the service was started with.' }),
        h('button.btn', { type: 'submit' }, 'Create project')))));
}

// --- shared pieces ---
async function loadNames() {
  const [e, s] = await Promise.all([api('GET', '/v1/endpoints'), api('GET', '/v1/sources')]);
  names = { endpoints: Object.fromEntries(e.data.map(x => [x.id, x])), sources: Object.fromEntries(s.data.map(x => [x.id, x])) };
}
const origin = e => e.source_id ? 'From ' + (names.sources[e.source_id]?.name || 'a deleted source') : e.customer === '_alerts' ? 'Hookento alert' : 'To ' + e.customer;
function summary(d = {}) {
  const parts = [['failed', 'failed', 'bad'], ['pending', 'waiting', 'wait'], ['delivering', 'sending', 'wait'], ['succeeded', 'delivered', 'good']].filter(([k]) => d[k]).map(([k, t, c]) => h('span.' + c, null, `${d[k]} ${t}`));
  return h('span', null, parts.length ? parts.flatMap((p, i) => i ? [', ', p] : [p]) : h('span.soft', null, 'No deliveries'));
}
const eventRow = e => h('li', null, h('a.row', { href: '#/events/' + e.id },
  h('span.type', null, e.type, e.recovered && h('span.tag', null, 'Recovered')), h('span', null, origin(e)), summary(e.deliveries), when(e.received_at)));
const head = (title, ...acts) => h('div.head', null, h('h1', null, title), h('div.acts', null, acts));
const empty = (...k) => h('div.empty', null, k);

const issueTitle = {
  source_silent: 'Source has gone quiet', missed_events: 'Events never arrived', bad_signature: 'Webhook rejected', poll_failed: "Can't check for missed events",
  endpoint_failing: 'Endpoint keeps failing', endpoint_gone: 'Endpoint is gone', delivery_failed: 'Delivery gave up', unconfirmed: 'Accepted but not processed'
};
function issueItem(i) {
  const ep = names.endpoints[i.subject], src = names.sources[i.subject];
  return h('li', null, h('div.item', null, h('div.issue', null,
    h('strong', null, issueTitle[i.kind] || i.kind), i.count > 1 && h('span.tag', null, `${i.count} times`),
    h('p', null, i.detail), h('p.soft', null, ep ? ep.url + ', ' : src ? src.name + ', ' : '', 'last seen ', when(i.last_seen_at))),
    h('div.acts', null,
      i.kind === 'unconfirmed' && ep && btn('Resend these', e => replayDialog(ep, 'unconfirmed')),
      i.kind === 'delivery_failed' && ep && btn('Resend failed', e => replayDialog(ep, 'failed')),
      i.kind === 'endpoint_gone' && ep && btn('Resume endpoint', e => run(e.target, async () => { await api('PATCH', '/v1/endpoints/' + ep.id, { status: 'active' }); await api('POST', `/v1/issues/${i.id}/resolve`); }, 'Endpoint resumed')),
      btn('Mark resolved', e => run(e.target, () => api('POST', `/v1/issues/${i.id}/resolve`), 'Marked resolved')))));
}

// --- pages ---
async function overview() {
  const [stats, issues, events] = await Promise.all([api('GET', '/v1/stats'), api('GET', '/v1/issues'), api('GET', '/v1/events?limit=8')]);
  const s = stats.last_24_hours;
  const none = !Object.keys(names.sources).length && !Object.keys(names.endpoints).length;
  return [head('Overview', btn('Send test event', sendDialog, '.main')),
    none ? empty(h('p', null, h('strong', null, 'Set up your first webhook.')), h('p', null, 'Receiving from Stripe, GitHub or another service? ', h('a', { href: '#/sources' }, 'Add a source'), '. Sending to your own customers? ', h('a', { href: '#/endpoints' }, 'Add an endpoint'), '.'))
      : [h('p.counts', null, h('span.good', null, h('b', null, s.succeeded.toLocaleString()), 'delivered'), h('span' + (s.failed ? '.bad' : '.soft'), null, h('b', null, s.failed.toLocaleString()), 'failed'), h('span' + (s.pending + s.delivering ? '.wait' : '.soft'), null, h('b', null, (s.pending + s.delivering).toLocaleString()), 'waiting')), h('p.soft', null, 'Deliveries in the last 24 hours'),
        h('h2', null, 'Needs attention'), issues.data.length ? h('ul.rows', null, issues.data.slice(0, 5).map(issueItem)) : h('p.soft', null, 'Nothing right now.'),
        issues.data.length > 5 && h('p', null, h('a', { href: '#/issues' }, `See all ${issues.data.length} issues`)),
        h('h2', null, 'Latest events'), events.data.length ? h('ul.rows', null, events.data.map(eventRow)) : h('p.soft', null, 'No events yet.')]];
}

async function eventsPage(q) {
  const p = new URLSearchParams();
  for (const k of ['type', 'customer', 'source_id', 'before']) if (q.get(k)) p.set(k, q.get(k));
  const { data } = await api('GET', '/v1/events?' + p);
  const go = (k, v) => { const n = new URLSearchParams(q); v ? n.set(k, v) : n.delete(k); if (k !== 'before') n.delete('before'); location.hash = '#/events?' + n; };
  const filters = h('div.filters', null,
    field({ name: 'type', label: 'Event type', value: q.get('type') || '', placeholder: 'invoice.paid' }),
    field({ name: 'customer', label: 'Customer', value: q.get('customer') || '' }),
    field({ name: 'source_id', label: 'Source', type: 'select', value: q.get('source_id') || '', options: [['', 'All'], ...Object.values(names.sources).map(s => [s.id, s.name])] }));
  filters.addEventListener('change', e => go(e.target.name, e.target.value.trim()));
  return [head('Events', btn('Send test event', sendDialog, '.main')), filters,
    data.length ? h('ul.rows', null, data.map(eventRow)) : empty(h('p', null, [...p].length ? 'No events match these filters.' : 'No events yet. They appear here as soon as one arrives or is sent.')),
    h('p', null, h('br'), q.get('before') && btn('Back to newest', () => go('before', '')), ' ', data.length === 50 && btn('Show older', () => go('before', data.at(-1).id)))];
}

function track(ev, d, attempts) {
  const stop = (cls, title, sub, extra) => h('li.' + cls, null, h('b', null, title), sub, extra && h('div.soft', null, extra));
  const stops = [stop('s-start', ev.source_id ? 'Received' : 'Sent', clock(ev.received_at))];
  attempts.forEach((a, i) => {
    const good = a.status_code >= 200 && a.status_code < 300;
    stops.push(stop(good ? 's-good' : 's-bad', good ? 'Accepted' : 'Attempt ' + (i + 1) + ' failed', clock(a.at), `${a.status_code || 'No answer'}, ${a.duration_ms} ms`));
  });
  const ep = names.endpoints[d.endpoint_id];
  if (d.status === 'pending') stops.push(ep?.status === 'paused' ? stop('s-wait', 'Waiting', 'Endpoint is paused') : stop('s-wait', attempts.length ? 'Next attempt' : 'Queued', ago(ep?.held_until && ep.held_until > d.next_attempt_at ? ep.held_until : d.next_attempt_at)));
  if (d.status === 'delivering') stops.push(stop('s-wait', 'Sending now', ''));
  if (d.status === 'failed') stops.push(stop('s-bad', 'Gave up', `after ${d.attempts} attempts`));
  if (d.confirmed_at) stops.push(stop('s-good', 'Processed', clock(d.confirmed_at)));
  else if (d.status === 'succeeded' && d.confirm_by) stops.push(new Date(d.confirm_by) > new Date() ? stop('s-wait', 'Awaiting confirmation', 'due ' + ago(d.confirm_by)) : stop('s-bad', 'Never confirmed', 'due ' + ago(d.confirm_by)));
  return h('ol.track', null, stops);
}
async function eventPage(id) {
  const r = await api('GET', '/v1/events/' + encodeURIComponent(id)), ev = r.event;
  return [h('p', null, h('a', { href: '#/events' }, 'All events')), head(ev.type),
    h('dl.facts', null, h('dt', null, 'Route'), h('dd', null, origin(ev)), h('dt', null, 'Arrived'), h('dd', null, new Date(ev.received_at).toLocaleString(), ev.recovered && ' (recovered, the webhook itself never came)'),
      h('dt', null, 'Event ID'), h('dd', null, h('code', null, ev.id)), ev.external_id && [h('dt', null, "Sender's ID"), h('dd', null, h('code', null, ev.external_id))]),
    h('h2', null, 'Journey'),
    r.deliveries.length ? r.deliveries.map(d => {
      const at = r.attempts.filter(a => a.delivery_id === d.id), last = at.at(-1);
      return h('section.journey', null, h('header', null, h('code', null, names.endpoints[d.endpoint_id]?.url || d.endpoint_id),
        ['succeeded', 'failed'].includes(d.status) && btn('Send again', e => run(e.target, () => api('POST', `/v1/deliveries/${d.id}/replay`), 'Queued to send again'))),
        track(ev, d, at), last && (last.error || last.response) && h('details', null, h('summary', null, 'Last response'), h('pre', null, [last.error, last.response].filter(Boolean).join('\n\n'))));
    }) : empty(h('p', null, 'There are no deliveries for this event. Either no endpoint matched it, or the endpoint was deleted since. ', h('a', { href: '#/endpoints' }, 'Check your endpoints'), '.')),
    h('h2', null, 'Payload'), h('pre', null, typeof r.body === 'string' ? r.body : JSON.stringify(r.body, null, 2)),
    ev.headers && h('details', null, h('summary', null, 'Request headers'), h('pre', null, Object.entries(ev.headers).map(([k, v]) => k + ': ' + v).join('\n')))];
}

async function endpointsPage() {
  const all = Object.values(names.endpoints);
  return [head('Endpoints', btn('Add endpoint', () => endpointDialog(), '.main')),
    h('p', null, 'URLs that Hookento delivers to: your own app for webhooks you receive, or a customer for events you send.'),
    all.length ? h('ul.rows', null, all.map(e => h('li', null, h('div.item', null, h('div', null, h('strong', null, e.url),
      h('p', null, e.source_id ? origin(e) : e.customer === '_alerts' ? "Receives Hookento's own alerts" : 'Customer ' + e.customer, ', ', e.event_types.length ? e.event_types.join(', ') : 'all event types'),
      h('p', null, e.status === 'paused' ? h('span.wait', null, 'Paused, events are being kept') : e.consecutive_failures ? h('span.bad', null, `${e.consecutive_failures} failures in a row`) : h('span.good', null, 'Active'),
        h('span.soft', null, [e.ordered && 'strict order', e.rate_per_second && `up to ${e.rate_per_second}/s`, e.confirm_within_seconds && `confirm within ${e.confirm_within_seconds} s`].filter(Boolean).map(x => ', ' + x).join('')))),
      h('div.acts', null, btn('Edit', () => endpointDialog(e)),
        btn(e.status === 'paused' ? 'Resume' : 'Pause', x => run(x.target, () => api('PATCH', '/v1/endpoints/' + e.id, { status: e.status === 'paused' ? 'active' : 'paused' }), e.status === 'paused' ? 'Endpoint resumed' : 'Endpoint paused')),
        btn('Resend', () => replayDialog(e, 'failed')),
        btn('New secret', () => confirmDialog('Create a new signing secret?', 'The current secret keeps working for 24 hours, so the receiver has time to switch.', 'Create secret', async () => {
          const r = await api('POST', `/v1/endpoints/${e.id}/rotate-secret`); setTimeout(() => secretDialog(r.signing_secret));
        })),
        btn('Delete', () => confirmDialog('Delete this endpoint?', `${e.url} and its delivery history will be removed. Waiting deliveries won't be sent. This can't be undone.`, 'Delete endpoint', () => api('DELETE', '/v1/endpoints/' + e.id)), '.danger'))))))
      : empty(h('p', null, 'No endpoints yet. Add one to start delivering events.'))];
}
const secretDialog = s => open(h('h2', null, 'Signing secret'), h('p', null, 'Give this to whoever runs the endpoint so they can check that requests come from you. It is only shown now.'), copyRow(s), h('div.acts', null, btn('Done', () => { close(); render(); }, '.main')));

function endpointDialog(e) {
  const sources = Object.values(names.sources);
  const fields = [
    !e && { name: 'kind', label: 'What should it receive?', type: 'select', value: sources.length ? 'source' : 'customer', onchange: () => sync(), options: [...(sources.length ? [['source', 'Webhooks from a source']] : []), ['customer', 'Events I send to a customer'], ['alerts', "Hookento's own alerts"]] },
    !e && sources.length && { name: 'source_id', label: 'Source', type: 'select', options: sources.map(s => [s.id, s.name]) },
    !e && { name: 'customer', label: 'Customer', required: true, hint: 'Your own name or ID for them. Use the same one when you send events.' },
    { name: 'url', label: 'URL', type: 'url', required: true, value: e?.url, placeholder: 'https://example.com/webhooks' },
    { name: 'types', label: 'Event types', value: e?.event_types.join(', '), placeholder: 'invoice.*, order.paid', hint: 'Separate with commas. Leave empty for all.' },
    { name: 'filter', label: 'Payload filter', type: 'textarea', value: Object.entries(e?.filter || {}).map(([k, v]) => `${k} = ${v.join(', ')}`).join('\n'), hint: 'One per line, such as data.currency = INR, USD. Leave empty for no filter.' },
    { name: 'rate_per_second', label: 'Most requests per second', type: 'number', min: 0, max: 10000, value: e?.rate_per_second ?? 0, hint: '0 means no limit.' },
    { name: 'confirm_within_seconds', label: 'Seconds allowed to confirm processing', type: 'number', min: 0, max: 604800, value: e?.confirm_within_seconds ?? 0, hint: '0 turns this off. Otherwise you get an issue when the receiver accepts an event but never confirms it.' },
    { name: 'ordered', label: 'Deliver in strict order', type: 'checkbox', value: e?.ordered, hint: 'One failing event holds up the ones behind it.' }].filter(Boolean);
  const form = formDialog(e ? 'Edit endpoint' : 'Add endpoint', fields, e ? 'Save changes' : 'Add endpoint', async v => {
    const body = { url: v.url, event_types: list(v.types), filter: parseFilter(v.filter), rate_per_second: v.rate_per_second, confirm_within_seconds: v.confirm_within_seconds, ordered: v.ordered };
    if (e) { await api('PATCH', '/v1/endpoints/' + e.id, body); close(); toast('Changes saved'); return render(); }
    if (v.kind === 'source') body.source_id = v.source_id; else body.customer = v.kind === 'alerts' ? '_alerts' : v.customer;
    const r = await api('POST', '/v1/endpoints', body);
    secretDialog(r.signing_secret);
  });
  function sync() {
    if (e) return;
    const k = form.elements.kind.value, show = (n, on) => { const f = form.querySelector(`[data-f=${n}]`); if (f) { f.hidden = !on; f.querySelector('input,select').disabled = !on; } };
    show('source_id', k === 'source'); show('customer', k === 'customer');
  }
  sync();
}
function replayDialog(ep, status) {
  formDialog('Resend events', [
    { name: 'status', label: 'Which deliveries?', type: 'select', value: status, options: [['failed', 'Ones that gave up'], ['unconfirmed', 'Accepted but never confirmed'], ['succeeded', 'Ones already delivered']] },
    { name: 'hours', label: 'From the last how many hours?', type: 'number', min: 1, max: 8760, value: 24, hint: 'They go to ' + ep.url + '.' }], 'Resend', async v => {
    const r = await api('POST', '/v1/replay', { endpoint_id: ep.id, status: v.status, since: new Date(Date.now() - v.hours * 36e5).toISOString() });
    close(); toast(r.replayed ? `${r.replayed} queued to send again` : 'Nothing matched, so nothing was resent'); await render();
  });
}

const providers = [['stripe', 'Stripe'], ['github', 'GitHub'], ['shopify', 'Shopify'], ['slack', 'Slack'], ['razorpay', 'Razorpay'], ['standard', 'Standard Webhooks'], ['hmac', 'Other, signed with HMAC SHA-256'], ['none', 'Other, unsigned']];
async function sourcesPage() {
  const all = Object.values(names.sources);
  return [head('Sources', btn('Add source', sourceDialog, '.main')), h('p', null, 'Services that send you webhooks. Each one gets its own address to send to.'),
    all.length ? h('ul.rows', null, all.map(s => h('li', null, h('div.item', null, h('div', null, h('strong', null, s.name), h('span.tag', null, providers.find(p => p[0] === s.provider)?.[1] || s.provider),
      h('p', null, s.last_event_at ? ['Last event ', when(s.last_event_at)] : h('span.soft', null, 'Nothing received yet'), s.poll_cursor && [', checked for missed events ', when(s.poll_cursor)]),
      h('p', null, h('code', null, s.ingest_url))), h('div.acts', null, btn('Show address', () => addressDialog(s)),
        btn('Delete', () => confirmDialog('Delete ' + s.name + '?', "Its events and endpoints will be removed too, and webhooks sent to its address will be rejected. This can't be undone.", 'Delete source', () => api('DELETE', '/v1/sources/' + s.id)), '.danger'))))))
      : empty(h('p', null, 'No sources yet. Add one to get an address you can give to Stripe, GitHub or any other sender.'))];
}
const addressDialog = s => open(h('h2', null, 'Address for ' + s.name), h('p', null, 'Paste this as the webhook URL in the sending service. Treat it as private.'), copyRow(s.ingest_url), h('div.acts', null, btn('Done', () => { close(); render(); }, '.main')));
function sourceDialog() {
  const form = formDialog('Add source', [
    { name: 'name', label: 'Name', required: true, placeholder: 'Stripe live' },
    { name: 'provider', label: 'Sent by', type: 'select', value: 'stripe', options: providers, onchange: () => sync() },
    { name: 'secret', label: 'Signing secret', type: 'password', required: true, hint: 'From the webhook settings in the sending service.' },
    { name: 'signature_header', label: 'Signature header', required: true, placeholder: 'X-Signature' },
    { name: 'id_header', label: 'Event ID header', placeholder: 'X-Event-Id', hint: 'Optional. Used to drop duplicates.' },
    { name: 'poll_api_key', label: 'Stripe key for finding missed events', type: 'password', hint: 'Optional. Use a restricted key that can only read events.' },
    { name: 'types', label: 'Event types you subscribed to', placeholder: 'invoice.*, charge.refunded', hint: 'Anything else Stripe lists is ignored. Leave empty only if you subscribed to all types.' },
    { name: 'hours', label: 'Warn me after this many quiet hours', type: 'number', min: 0, max: 8760, value: 0, hint: '0 turns this off.' }], 'Add source', async v => {
    const s = await api('POST', '/v1/sources', { name: v.name, provider: v.provider, secret: v.secret, signature_header: v.signature_header, id_header: v.id_header, poll_api_key: v.poll_api_key, expected_types: list(v.types || ''), max_silence_seconds: v.hours * 3600 });
    addressDialog(s);
  });
  function sync() {
    const p = form.elements.provider.value, show = (n, on) => { const f = form.querySelector(`[data-f=${n}]`); f.hidden = !on; f.querySelector('input').disabled = !on; };
    show('secret', p !== 'none'); show('signature_header', p === 'hmac'); show('id_header', p === 'hmac' || p === 'none'); show('poll_api_key', p === 'stripe'); show('types', p === 'stripe');
  }
  sync();
}
function sendDialog() {
  const customers = [...new Set(Object.values(names.endpoints).map(e => e.customer).filter(c => c && c !== '_alerts'))];
  formDialog('Send test event', [
    { name: 'customer', label: 'Customer', required: true, value: customers[0], hint: customers.length ? 'This really is delivered to their endpoints.' : 'No customer endpoints exist yet, so this will be stored but not delivered.' },
    { name: 'type', label: 'Event type', required: true, value: 'test.ping' },
    { name: 'data', label: 'Data (JSON)', type: 'textarea', required: true, value: '{\n  "hello": "world"\n}' }], 'Send event', async v => {
    let data; try { data = JSON.parse(v.data); } catch { throw new Error("The data isn't valid JSON."); }
    const r = await api('POST', '/v1/events', { customer: v.customer, type: v.type, data });
    close(); location.hash = '#/events/' + r.id;
  });
}
async function issuesPage(q) {
  const all = q.get('all') === 'true', { data } = await api('GET', '/v1/issues?all=' + all);
  const openOnes = data.filter(i => !i.resolved_at), done = data.filter(i => i.resolved_at);
  return [head('Issues', h('a.btn', { href: all ? '#/issues' : '#/issues?all=true' }, all ? 'Hide resolved' : 'Show resolved')),
    openOnes.length ? h('ul.rows', null, openOnes.map(issueItem)) : empty(h('p', null, 'No open issues. Hookento lists a problem here when a source goes quiet, events go missing or an endpoint fails.')),
    done.length > 0 && [h('h2', null, 'Resolved'), h('ul.rows', null, done.map(i => h('li', null, h('div.item', null, h('div', null, h('strong', null, issueTitle[i.kind] || i.kind), h('p', null, i.detail), h('p.soft', null, 'Resolved ', when(i.resolved_at)))))))]];
}

// --- router ---
const pages = { '': ['Overview', overview], events: ['Events', eventsPage], endpoints: ['Endpoints', endpointsPage], sources: ['Sources', sourcesPage], issues: ['Issues', issuesPage] };
let turn = 0;
async function render() {
  if (!key) return login();
  const mine = ++turn, [path, query] = location.hash.replace(/^#\/?/, '').split('?'), [page, id] = path.split('/');
  const known = pages[page] ? page : '';
  let body, open = [];
  try {
    const [, iss] = await Promise.all([loadNames(), api('GET', '/v1/issues')]);
    open = iss.data;
    body = page === 'events' && id ? await eventPage(id) : await pages[known][1](new URLSearchParams(query));
  } catch (e) {
    if (!key) return;
    body = [head("This page didn't load"), h('p.err', null, e.message === 'not found' ? "That item doesn't exist. It may have been deleted or passed its retention period." : e.message), btn('Try again', render)];
  }
  if (mine !== turn || !key) return; // a newer render has started
  const main = h('main', null, body), old = app.querySelector('main');
  const keep = old && old.dataset.at === location.hash;
  const opened = keep ? [...old.querySelectorAll('details')].map(d => d.open) : [];
  main.dataset.at = location.hash;
  main.querySelectorAll('details').forEach((d, i) => { d.open = !!opened[i]; });
  const y = scrollY;
  app.replaceChildren(h('div.shell', null, h('nav.side', { 'aria-label': 'Main' }, h('div.brand', null, h('img', { src: '/assets/icon.svg', alt: '' }), 'Hookento'),
    Object.entries(pages).map(([k, [t]]) => h('a', { href: '#/' + k, 'aria-current': k === known && 'page' }, t, k === 'issues' && open.length > 0 && h('span.badge', null, String(open.length)))),
    h('button.out', { type: 'button', onclick: signOut }, 'Sign out')), main));
  document.title = pages[known][0] + ' | Hookento';
  scrollTo(0, keep ? y : 0);
}
addEventListener('hashchange', render);
// Refresh in place, but never under someone who is using the page.
setInterval(() => {
  const busy = dlg.open || document.hidden || !key || (document.activeElement && document.activeElement !== document.body) || String(getSelection());
  if (!busy) render();
}, 5000);
render();
