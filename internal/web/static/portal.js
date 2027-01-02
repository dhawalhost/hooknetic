// What a customer sees: their own endpoints and events, and nothing else.
import { $, btn, close, confirmDialog, copyRow, dlg, formDialog, h, hooks, open, run, summary, track, when } from './ui.js';
const app = $('#app');
const token = location.hash.slice(1) || sessionStorage.getItem('hp') || '';
try { sessionStorage.setItem('hp', token); } catch { /* the link still works, a reload won't */ }
history.replaceState(null, '', '/portal'); // keep the token out of history and screenshots
let view = '', endpoints = {};

async function api(method, path, body) {
  let res;
  try { res = await fetch('/portal-api' + path, { method, headers: { Authorization: 'Bearer ' + token }, body: body && JSON.stringify(body) }); }
  catch { throw new Error("Can't connect. Check your internet connection and try again."); }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw Object.assign(new Error(data.message || 'Request failed with status ' + res.status), { expired: res.status === 401 });
  return Array.isArray(data.data) ? data : data.data ?? {};
}
const secretDialog = s => open(h('h2', null, 'Signing secret'), h('p', null, 'Use this on your server to check that requests are genuine. It is only shown now.'), copyRow(s), h('div.acts', null, btn('Done', () => { close(); render(); }, '.main')));
function endpointDialog(e) {
  formDialog(e ? 'Edit endpoint' : 'Add endpoint', [
    { name: 'url', label: 'URL', type: 'url', required: true, value: e?.url, placeholder: 'https://example.com/webhooks' },
    { name: 'types', label: 'Event types', value: e?.event_types.join(', '), placeholder: 'invoice.*, order.paid', hint: 'Separate with commas. Leave empty for all.' }], e ? 'Save changes' : 'Add endpoint', async v => {
    const body = { url: v.url, event_types: v.types.split(',').map(x => x.trim()).filter(Boolean) };
    if (e) { await api('PATCH', '/endpoints/' + e.id, body); close(); return render(); }
    secretDialog((await api('POST', '/endpoints', body)).signing_secret);
  });
}
const go = id => { view = id; render(); scrollTo(0, 0); };

async function home(mine) {
  const { data } = await api('GET', '/events?limit=50');
  return [h('div.head', null, h('h1', null, 'Your webhooks'), btn('Add endpoint', () => endpointDialog(), '.main')),
    h('h2', null, 'Endpoints'),
    mine.length ? h('ul.rows', null, mine.map(e => h('li', null, h('div.item', null, h('div', null, h('strong', null, e.url),
      h('p', null, e.event_types.length ? e.event_types.join(', ') : 'All event types'),
      h('p', null, e.status === 'paused' ? h('span.wait', null, 'Paused, events are being kept') : e.consecutive_failures ? h('span.bad', null, `${e.consecutive_failures} failures in a row`) : h('span.good', null, 'Active'))),
      h('div.acts', null, btn('Edit', () => endpointDialog(e)),
        btn(e.status === 'paused' ? 'Resume' : 'Pause', x => run(x.target, () => api('PATCH', '/endpoints/' + e.id, { status: e.status === 'paused' ? 'active' : 'paused' }), e.status === 'paused' ? 'Endpoint resumed' : 'Endpoint paused')),
        btn('New secret', () => confirmDialog('Create a new signing secret?', 'The current secret keeps working for 24 hours, so you have time to switch.', 'Create secret', async () => { const r = await api('POST', `/endpoints/${e.id}/rotate-secret`); setTimeout(() => secretDialog(r.signing_secret)); })),
        btn('Delete', () => confirmDialog('Delete this endpoint?', `${e.url} will stop receiving events. This can't be undone.`, 'Delete endpoint', () => api('DELETE', '/endpoints/' + e.id)), '.danger'))))))
      : h('div.empty', null, h('p', null, 'Add the address of your server to start receiving events.')),
    h('h2', null, 'Recent events'),
    data.length ? h('ul.rows', null, data.map(e => h('li', null, h('a.row.three', { href: '#', onclick: x => { x.preventDefault(); go(e.id); } }, h('span.type', null, e.type), summary(e.deliveries), when(e.received_at))))) : h('p.soft', null, 'No events yet.')];
}
async function eventPage(id) {
  const r = await api('GET', '/events/' + id);
  return [h('p', null, btn('Back to all events', () => go(''))), h('div.head', null, h('h1', null, r.event.type)), h('p.soft', null, new Date(r.event.received_at).toLocaleString()),
    r.deliveries.map(d => { const at = r.attempts.filter(a => a.delivery_id === d.id), last = at.at(-1);
      return h('section.journey', null, h('header', null, h('code', null, endpoints[d.endpoint_id]?.url || d.endpoint_id), ['succeeded', 'failed'].includes(d.status) && btn('Send again', e => run(e.target, () => api('POST', `/deliveries/${d.id}/replay`), 'Queued to send again'))),
        track(r.event, d, at, endpoints[d.endpoint_id]), last && (last.error || last.response) && h('details', null, h('summary', null, 'Last response'), h('pre', null, [last.error, last.response].filter(Boolean).join('\n\n')))); }),
    h('h2', null, 'Payload'), h('pre', null, typeof r.body === 'string' ? r.body : JSON.stringify(r.body, null, 2))];
}
let turn = 0;
async function render() {
  const mine = ++turn;
  let body;
  try {
    const m = await api('GET', '/home');
    endpoints = Object.fromEntries(m.endpoints.map(e => [e.id, e]));
    body = view ? await eventPage(view) : await home(m.endpoints);
  } catch (e) {
    body = e.expired ? [h('h1', null, 'This link has expired'), h('p', null, 'Ask the company that sent it to you for a new one.')] : [h('h1', null, "This page didn't load"), h('p.err', null, e.message), btn('Try again', render)];
  }
  if (mine !== turn) return;
  const opened = [...app.querySelectorAll('details')].map(d => d.open), y = scrollY;
  const main = h('main.solo', null, body);
  main.querySelectorAll('details').forEach((d, i) => { d.open = !!opened[i]; });
  app.replaceChildren(main); scrollTo(0, y);
}
hooks.render = render;
setInterval(() => { if (!dlg.open && !document.hidden && (!document.activeElement || document.activeElement === document.body) && !String(getSelection())) render(); }, 5000);
render();
