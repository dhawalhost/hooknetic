import { $, ago, btn, close, confirmDialog, copyRow, dlg, field, formDialog, h, hooks, open, run, summary, toast, track, when } from './ui.js';
const app = $('#app');

// Signed in either as a user, with a cookie this script can't read, or with one project's API key.
let key = sessionStorage.getItem('hk') || '', me = null, project = '';
const signedIn = () => key || (me && project);
const remember = (k, v) => { try { v ? localStorage.setItem(k, v) : localStorage.removeItem(k); } catch { /* only a convenience */ } };
let names = { endpoints: {}, sources: {} };

async function api(method, path, body, token = key) {
  const headers = token ? { Authorization: 'Bearer ' + token } : { 'X-Hookento-Project': project || '-' };
  let res;
  try {
    res = await fetch(path, { method, headers, body: body && JSON.stringify(body) });
  } catch { throw new Error("Can't reach Hookento. Check that the service is running."); }
  const data = await res.json().catch(() => ({}));
  // Lists keep their wrapper; single results are unwrapped.
  const result = Array.isArray(data.data) ? data : data.data ?? {};
  if (res.status === 401 && token === key && key) { signOut(); throw new Error('That API key no longer works. Sign in again.'); }
  if (res.status === 401 && !token && me) { me = null; login(); throw new Error('You were signed out. Sign in again.'); }
  if (!res.ok) throw new Error(data.message || 'Request failed with status ' + res.status);
  return result;
}

async function signOut() {
  if (!key) await api('POST', '/auth/signout').catch(() => {});
  sessionStorage.removeItem('hk'); key = ''; me = null; project = '';
  if (dlg.open) dlg.close();
  history.replaceState(null, '', '/'); login();
}
// Loads the signed-in user. Returns false when there isn't one.
async function loadMe(pick) {
  const res = await fetch('/auth/me', { headers: { 'X-Hookento-Project': '-' } });
  if (res.status === 401) return false;
  if (!res.ok) throw new Error("Can't load your account. Try again in a moment.");
  me = (await res.json()).data;
  let want = pick || project;
  try { want = want || localStorage.getItem('hkp'); } catch { /* only a convenience */ }
  project = (me.projects.find(p => p.id === want) || me.projects[0])?.id || '';
  return true;
}
const myRole = () => key ? 'owner' : me?.projects.find(p => p.id === project)?.role;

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
let screen = 0, options;
async function login(mode) {
  const mine = ++screen, [page, token] = location.hash.replace(/^#\/?/, '').split('/');
  const invite = page === 'join' ? token : '', reset = page === 'reset' ? token : '';
  // Loaded once, so switching forms is instant and can't wipe what someone has started typing.
  if (!options) {
    const o = await fetch('/auth/options').then(r => r.json()).then(r => r.data).catch(() => ({}));
    options ||= o;
    if (mine !== screen) return;
  }
  mode = reset ? 'reset' : mode || (invite ? 'signup' : 'signin');
  const err = h('p.err', { role: 'alert', hidden: true });
  const attempt = fn => async e => {
    e.preventDefault(); err.hidden = true;
    const b = e.target.querySelector('[type=submit]'); b.disabled = true;
    try { await fn(Object.fromEntries(new FormData(e.target))); } catch (x) { err.textContent = x.message; err.hidden = false; } finally { b.disabled = false; }
  };
  const enter = async () => { history.replaceState(null, '', '/'); await loadMe(); render(); };
  const email = { name: 'email', label: 'Email', type: 'email', required: true };
  const password = { name: 'password', label: 'Password', type: 'password', required: true };
  const fresh = { ...password, hint: 'At least 10 characters.' };
  const submit = t => h('button.btn.main', { type: 'submit' }, t);
  const form = {
    signin: () => h('form', { onsubmit: attempt(async f => {
      await api('POST', '/auth/signin', f, ''); if (invite) await api('POST', '/auth/join', { invite }, ''); await enter();
    }) }, field(email), field(password), submit(invite ? 'Sign in and join' : 'Sign in')),
    signup: () => h('form', { onsubmit: attempt(async f => { await api('POST', '/auth/signup', { ...f, invite }, ''); await enter(); }) },
      field(email), field(fresh), !invite && !options.open_signup && field({ name: 'admin_token', label: 'Admin token', type: 'password', required: true, hint: 'The HOOKENTO_ADMIN_TOKEN value the service was started with. Or ask a project owner for an invitation link.' }),
      submit(invite ? 'Create account and join' : 'Create account')),
    reset: () => h('form', { onsubmit: attempt(async f => { await api('POST', '/auth/reset', { ...f, token: reset }, ''); await enter(); }) }, field({ ...fresh, label: 'New password' }), submit('Save password and sign in'))
  }[mode]();
  app.replaceChildren(h('div.login', null,
    h('div.brand', null, h('img', { src: '/assets/icon.svg', alt: '' }), 'Hookento'),
    invite && h('p', null, "You've been invited to a project."), err, form,
    mode !== 'reset' && h('p.switch', null, mode === 'signin' ? 'New here? ' : 'Already have an account? ', h('button.link', { type: 'button', onclick: () => login(mode === 'signin' ? 'signup' : 'signin') }, mode === 'signin' ? 'Create an account' : 'Sign in')),
    mode === 'signin' && !invite && h('details', null, h('summary', null, 'Use a project API key instead'),
      h('form', { onsubmit: attempt(async f => { const k = f.key.trim(); await api('GET', '/v1/stats', null, k); key = k; sessionStorage.setItem('hk', k); render(); }) },
        field({ name: 'key', label: 'Project API key', type: 'password', required: true, hint: 'A full or read-only key. It is forgotten when you close this tab.' }), h('button.btn', { type: 'submit' }, 'Open project')))));
}
function projectDialog() {
  formDialog('Create project', [{ name: 'name', label: 'Project name', required: true, placeholder: 'My store' }], 'Create project', async v => {
    const r = await api('POST', '/auth/projects', v, ''); await loadMe(r.id); remember('hkp', project); close(); location.hash = '#/'; render();
  });
}
function firstProject() {
  app.replaceChildren(h('div.login', null, h('div.brand', null, h('img', { src: '/assets/icon.svg', alt: '' }), 'Hookento'),
    h('h1', null, 'Create your first project'), h('p', null, 'A project holds its own sources, endpoints and events. Use one for each app or environment.'),
    h('div.acts', null, btn('Create project', projectDialog, '.main'), btn('Sign out', signOut))));
}

// --- shared pieces ---
async function loadNames() {
  const [e, s] = await Promise.all([api('GET', '/v1/endpoints'), api('GET', '/v1/sources')]);
  names = { endpoints: Object.fromEntries(e.data.map(x => [x.id, x])), sources: Object.fromEntries(s.data.map(x => [x.id, x])) };
}
const origin = e => e.source_id ? 'From ' + (names.sources[e.source_id]?.name || 'a deleted source') : e.customer === '_alerts' ? 'Hookento alert' : 'To ' + e.customer;
const eventRow = e => h('li', null, h('a.row', { href: '#/events/' + e.id },
  h('span.type', null, e.type, e.recovered && h('span.tag', null, 'Recovered')), h('span', null, origin(e)), summary(e.deliveries), when(e.received_at)));
const head = (title, ...acts) => h('div.head', null, h('h1', null, title), h('div.acts', null, acts));
const empty = (...k) => h('div.empty', null, k);

const issueTitle = {
  source_silent: 'Source has gone quiet', missed_events: 'Events never arrived', bad_signature: 'Webhook rejected', poll_failed: "Can't check for missed events",
  subscription: 'Webhook is off at the sender', subscription_types: 'Sender dropped an event type', format_changed: 'Payload format changed', limit_reached: 'Monthly limit reached',
  endpoint_failing: 'Endpoint keeps failing', endpoint_gone: 'Endpoint is gone', delivery_failed: 'Delivery gave up', unconfirmed: 'Accepted but not processed'
};
function issueItem(i) {
  const ep = names.endpoints[i.subject], src = names.sources[i.subject.split(' ')[0]];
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
        track(ev, d, at, names.endpoints[d.endpoint_id]), last && (last.error || last.response) && h('details', null, h('summary', null, 'Last response'), h('pre', null, [last.error, last.response].filter(Boolean).join('\n\n'))));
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
        h('span.soft', null, [e.ordered && 'strict order', e.template && 'uses a template', e.rate_per_second && `up to ${e.rate_per_second}/s`, e.confirm_within_seconds && `confirm within ${e.confirm_within_seconds} s`].filter(Boolean).map(x => ', ' + x).join('')))),
      h('div.acts', null, btn('Edit', () => endpointDialog(e)),
        e.customer && e.customer !== '_alerts' && btn('Portal link', () => portalDialog(e.customer)),
        btn(e.status === 'paused' ? 'Resume' : 'Pause', x => run(x.target, () => api('PATCH', '/v1/endpoints/' + e.id, { status: e.status === 'paused' ? 'active' : 'paused' }), e.status === 'paused' ? 'Endpoint resumed' : 'Endpoint paused')),
        btn('Resend', () => replayDialog(e, 'failed')),
        btn('New secret', () => confirmDialog('Create a new signing secret?', 'The current secret keeps working for 24 hours, so the receiver has time to switch.', 'Create secret', async () => {
          const r = await api('POST', `/v1/endpoints/${e.id}/rotate-secret`); setTimeout(() => secretDialog(r.signing_secret));
        })),
        btn('Delete', () => confirmDialog('Delete this endpoint?', `${e.url} and its delivery history will be removed. Waiting deliveries won't be sent. This can't be undone.`, 'Delete endpoint', () => api('DELETE', '/v1/endpoints/' + e.id)), '.danger'))))))
      : empty(h('p', null, 'No endpoints yet. Add one to start delivering events.'))];
}
function portalDialog(customer) {
  formDialog('Portal link for ' + customer, [{ name: 'hours', label: 'Works for how many hours?', type: 'number', min: 1, max: 168, value: 24, hint: 'Whoever has the link can manage this customer\'s endpoints and see their events. It can\'t be cancelled early.' }], 'Create link', async v => {
    const r = await api('POST', '/v1/portal-links', { customer, hours: v.hours });
    open(h('h2', null, 'Portal link for ' + customer), copyRow(r.url), h('p.soft', null, 'Stops working on ' + new Date(r.expires_at).toLocaleString()), h('div.acts', null, btn('Done', close, '.main')));
  });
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
    { name: 'template', label: 'Payload template', type: 'textarea', value: e?.template, placeholder: '{"text": "Order {{data.id}} paid"}', hint: 'Optional JSON that replaces the payload. {{data.id}} copies a value from the event. Leave empty to send events unchanged.' },
    { name: 'rate_per_second', label: 'Most requests per second', type: 'number', min: 0, max: 10000, value: e?.rate_per_second ?? 0, hint: '0 means no limit.' },
    { name: 'confirm_within_seconds', label: 'Seconds allowed to confirm processing', type: 'number', min: 0, max: 604800, value: e?.confirm_within_seconds ?? 0, hint: '0 turns this off. Otherwise you get an issue when the receiver accepts an event but never confirms it.' },
    { name: 'ordered', label: 'Deliver in strict order', type: 'checkbox', value: e?.ordered, hint: 'One failing event holds up the ones behind it.' }].filter(Boolean);
  const form = formDialog(e ? 'Edit endpoint' : 'Add endpoint', fields, e ? 'Save changes' : 'Add endpoint', async v => {
    const body = { url: v.url, event_types: list(v.types), filter: parseFilter(v.filter), template: v.template, rate_per_second: v.rate_per_second, confirm_within_seconds: v.confirm_within_seconds, ordered: v.ordered };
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
    { name: 'repo', label: 'Repository', placeholder: 'owner/name', hint: 'Optional. Needed to find missed events.' },
    { name: 'shop', label: 'Store address', placeholder: 'your-store.myshopify.com', hint: 'Optional. Needed to find missed orders.' },
    { name: 'poll_api_key', label: 'Key for finding missed events', type: 'password', hint: ' ' },
    { name: 'types', label: 'Event types you subscribed to', placeholder: 'orders/updated, orders/create', hint: 'Used to spot missed orders.' },
    { name: 'hours', label: 'Warn me after this many quiet hours', type: 'number', min: 0, max: 8760, value: 0, hint: '0 turns this off.' }], 'Add source', async v => {
    const s = await api('POST', '/v1/sources', { name: v.name, provider: v.provider, secret: v.secret, signature_header: v.signature_header, id_header: v.id_header, poll_api_key: v.poll_api_key, connection: v.repo ? { repo: v.repo } : v.shop ? { shop: v.shop } : undefined, expected_types: list(v.types || ''), max_silence_seconds: v.hours * 3600 });
    addressDialog(s);
  });
  function sync() {
    const p = form.elements.provider.value, show = (n, on) => { const f = form.querySelector(`[data-f=${n}]`); f.hidden = !on; f.querySelector('input').disabled = !on; };
    show('secret', p !== 'none'); show('signature_header', p === 'hmac'); show('id_header', p === 'hmac' || p === 'none'); show('repo', p === 'github'); show('shop', p === 'shopify'); show('types', p === 'shopify');
    const hints = { stripe: 'Optional. Use a restricted key that can only read events and webhook endpoints.', github: 'Optional. A fine-grained token with read access to this repository\'s webhooks.', shopify: 'Optional. An Admin API token, or client-id:client-secret from the Dev Dashboard, that can read orders.' };
    show('poll_api_key', p in hints); form.querySelector('[data-f=poll_api_key] .hint').textContent = hints[p] || '';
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

const roles = { full: 'Full access', send: 'Send events only', read: 'Read only' };
async function settingsPage() {
  const [keys, u, members, lic] = await Promise.all([api('GET', '/v1/keys'), api('GET', '/v1/usage'), api('GET', '/v1/members'), api('GET', '/v1/license')]);
  const owner = myRole() === 'owner', day = t => new Date(t).toLocaleDateString();
  const total = u.received + u.sent;
  return [head('Settings'),
    lic.state !== 'not_needed' && [h('h2', null, 'Licence'), h('p' + ({ active: '', grace: '.wait' }[lic.state] ?? '.bad'), null, { active: () => `Licensed to ${lic.customer} until ${day(lic.expires)}.`, grace: () => `The licence for ${lic.customer} expired on ${day(lic.expires)}. Renew it soon: two weeks after that date, sending is limited.`, expired: () => `The licence for ${lic.customer} expired on ${day(lic.expires)}. Sending is limited, but webhooks are still received.`, missing: () => `${lic.problem} Sending is limited, but webhooks are still received.` }[lic.state]())],
    h('h2', null, 'Usage this month'), h('p.counts', null, h('span', null, h('b', null, u.received.toLocaleString()), 'received'), h('span', null, h('b', null, u.sent.toLocaleString()), 'sent')),
    h('p.soft', null, u.monthly_limit ? `${total.toLocaleString()} of ${u.monthly_limit.toLocaleString()} events used. At the limit, sending stops but webhooks are still received.` : 'No monthly limit.'),
    (owner || members.data.length > 0) && [h('div.head.sub', null, h('h2', null, 'People'), owner && btn('Invite someone', inviteDialog)), !members.data.length && h('p.soft', null, 'Nobody has an account in this project yet, only API keys.'), h('ul.rows', null, members.data.map(m => h('li', null, h('div.item', null,
      h('div', null, h('strong', null, m.email), h('span.tag', null, people[m.role]), me?.user.id === m.id && h('span.tag', null, 'You')),
      owner && h('div.acts', null, btn('Change role', () => roleDialog(m)), btn('Remove', () => confirmDialog('Remove ' + m.email + '?', 'They lose access to this project right away.', 'Remove person', async () => { await api('DELETE', '/v1/members/' + m.id); if (me?.user.id === m.id) { await loadMe(); } }), '.danger'))))))],
    h('div.head.sub', null, h('h2', null, 'API keys'), owner && btn('Create API key', keyDialog)), !keys.data.some(k => !k.revoked_at) && h('p.soft', null, 'No keys yet. Your code needs one to send events.'), h('ul.rows', null, keys.data.filter(k => !k.revoked_at).map(k => h('li', null, h('div.item', null,
      h('div', null, h('strong', null, k.name), h('span.tag', null, roles[k.role]), h('p.soft', null, 'Created ', when(k.created_at))),
      owner && h('div.acts', null, btn('Revoke', () => confirmDialog('Revoke ' + k.name + '?', "Anything using this key stops working right away. This can't be undone.", 'Revoke key', () => api('DELETE', '/v1/keys/' + k.id)), '.danger')))))),
    me && !key && [h('h2', null, 'Your account'), h('p', null, me.user.email), btn('Change password', passwordDialog)]];
}
const people = { owner: 'Owner', member: 'Member', viewer: 'View only' };
const roleField = value => ({ name: 'role', label: 'Role', type: 'select', value, options: Object.entries(people), hint: 'Owners manage people and API keys. Members do everything else. View only can look but not change anything.' });
function inviteDialog() {
  formDialog('Invite someone', [roleField('member')], 'Create invitation', async v => {
    const r = await api('POST', '/v1/invites', v);
    open(h('h2', null, 'Send them this link'), h('p', null, 'It works once, for whoever opens it first, and expires in 7 days.'), copyRow(r.url), h('div.acts', null, btn('Done', close, '.main')));
  });
}
function roleDialog(m) {
  formDialog('Change role for ' + m.email, [roleField(m.role)], 'Save role', async v => { await api('PATCH', '/v1/members/' + m.id, v); if (me) await loadMe(); close(); await render(); });
}
function passwordDialog() {
  formDialog('Change password', [{ name: 'current', label: 'Current password', type: 'password', required: true }, { name: 'new', label: 'New password', type: 'password', required: true, hint: 'At least 10 characters. Other devices are signed out.' }], 'Change password', async v => { await api('POST', '/auth/password', v); close(); toast('Password changed'); });
}
function keyDialog() {
  formDialog('Create API key', [{ name: 'name', label: 'Name', required: true, placeholder: 'Checkout service' }, { name: 'role', label: 'What can it do?', type: 'select', value: 'send', options: Object.entries(roles) }], 'Create key', async v => {
    const r = await api('POST', '/v1/keys', v);
    open(h('h2', null, 'Save this key'), h('p', null, 'It is only shown now.'), copyRow(r.api_key), h('div.acts', null, btn('Done', () => { close(); render(); }, '.main')));
  });
}

// --- router ---
const pages = { '': ['Overview', overview], events: ['Events', eventsPage], endpoints: ['Endpoints', endpointsPage], sources: ['Sources', sourcesPage], issues: ['Issues', issuesPage], settings: ['Settings', settingsPage] };
let turn = 0;
async function render() {
  const link = /^#\/(join|reset)\//.exec(location.hash);
  if (link && !(link[1] === 'join' && me)) { key = ''; if (link[1] === 'join' && !me) await loadMe().catch(() => {}); if (!me || link[1] === 'reset') return login(); }
  if (link && me) {
    const invite = location.hash.split('/')[2]; history.replaceState(null, '', '/');
    try { await api('POST', '/auth/join', { invite }, ''); await loadMe(); toast('You joined the project'); } catch (e) { toast(e.message); }
  }
  if (!key && !me) { try { if (!await loadMe()) return login(); } catch (e) { return login(); } }
  if (!key && !project) return firstProject();
  const mine = ++turn, [path, query] = location.hash.replace(/^#\/?/, '').split('?'), [page, id] = path.split('/');
  const known = pages[page] ? page : '';
  let body, open = [];
  try {
    const [, iss] = await Promise.all([loadNames(), api('GET', '/v1/issues')]);
    open = iss.data;
    body = page === 'events' && id ? await eventPage(id) : await pages[known][1](new URLSearchParams(query));
  } catch (e) {
    if (!signedIn()) return;
    body = [head("This page didn't load"), h('p.err', null, e.message === 'not found' ? "That item doesn't exist. It may have been deleted or passed its retention period." : e.message), btn('Try again', render)];
  }
  if (mine !== turn || !signedIn()) return; // a newer render has started
  const main = h('main', null, body), old = app.querySelector('main');
  const keep = old && old.dataset.at === location.hash;
  const opened = keep ? [...old.querySelectorAll('details')].map(d => d.open) : [];
  main.dataset.at = location.hash;
  main.querySelectorAll('details').forEach((d, i) => { d.open = !!opened[i]; });
  const y = scrollY;
  app.replaceChildren(h('div.shell', null, h('nav.side', { 'aria-label': 'Main' }, h('div.brand', null, h('img', { src: '/assets/icon.svg', alt: '' }), 'Hookento'),
    me && !key && h('div.pick', null, h('select', { 'aria-label': 'Project', onchange: e => { if (e.target.value === '+') { e.target.value = project; return projectDialog(); } project = e.target.value; remember('hkp', project); e.target.blur(); location.hash === '#/' || !location.hash ? render() : location.hash = '#/'; } },
      me.projects.map(p => h('option', { value: p.id, selected: p.id === project }, p.name)), h('option', { value: '+' }, 'Create project…'))),
    Object.entries(pages).map(([k, [t]]) => h('a', { href: '#/' + k, 'aria-current': k === known && 'page' }, t, k === 'issues' && open.length > 0 && h('span.badge', null, String(open.length)))),
    h('button.out', { type: 'button', onclick: signOut }, 'Sign out')), main));
  document.title = pages[known][0] + ' | Hookento';
  scrollTo(0, keep ? y : 0);
}
addEventListener('hashchange', render);
hooks.render = render;
// Refresh in place, but never under someone who is using the page.
setInterval(() => {
  const busy = dlg.open || document.hidden || !signedIn() || (document.activeElement && document.activeElement !== document.body) || String(getSelection());
  if (!busy) render();
}, 5000);
render();
