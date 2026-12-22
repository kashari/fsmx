// One fsmx.wasm instance in a Web Worker, so long layouts never freeze the page.
//
// TinyGo built without a scheduler cannot recover() a panic: the module traps instead.
// The worker then starts a fresh instance and replays every request that changed state
// (example, loaded files, opened JSON, source index), so the page keeps working. Keys are
// content hashes, so they are the same after a replay.
import { instantiate } from './runtime.js?v=__V__';

let module = null, call = null, lastErr = '';
const log = { sample: null, source: null, open: new Map(), files: new Map() };

async function fresh() {
  lastErr = '';
  // TinyGo prints panics on stdout: keep the last lines of both streams for the error message.
  call = await instantiate(module, (fd, line) => {
    lastErr = (lastErr + '\n' + line).slice(-2000);
    if (!line.startsWith('panic:')) (fd === 2 ? console.warn : console.log)('[fsmx.wasm]', line);
  });
}

function replay() {
  if (log.sample) call('POST', 'sample', log.sample);
  if (log.source) call('POST', 'source', log.source);
  for (const text of log.open.values()) call('POST', 'open', text);
  const all = [...log.files.values()];
  for (const explicit of [true, false]) {
    const files = all.filter(f => f.explicit === explicit).map(f => ({ path: f.path, text: f.text }));
    if (files.length) call('POST', 'load', JSON.stringify({ files, explicit }));
  }
}

// Remember what a successful request changed, for replay.
function remember(method, route, body) {
  if (method !== 'POST') return;
  if (route === 'sample') log.sample = body;
  else if (route === 'source') log.source = body;
  else if (route === 'open') log.open.set(body, body);
  else if (route === 'load') {
    const r = JSON.parse(body);
    for (const f of r.files) log.files.set(f.path, { path: f.path, text: f.text, explicit: !!r.explicit });
    if (r.files.length) log.sample = null;
  } else if (route === 'forget') for (const p of JSON.parse(body).paths) log.files.delete(p);
}

// Strictly one message at a time, including the rebuild after a trap.
let chain = Promise.resolve();
onmessage = ({ data }) => { chain = chain.then(() => handle(data)) };

async function handle(data) {
  if (data.module) {
    module = data.module;
    try { await fresh(); postMessage({ ready: true }) } catch (e) { postMessage({ ready: false, error: String(e.message || e) }) }
    return;
  }
  const { id, method, target, body } = data;
  try {
    const r = call(method, target, body);
    if (r.status < 400) remember(method, target.split('?')[0], body);
    postMessage({ id, status: r.status, text: r.text, mem: call.memory.buffer.byteLength });
  } catch (e) {
    // A trap: the instance is unusable. Report what Go printed, then rebuild.
    const why = (lastErr.trim().split('\n').filter(l => l.startsWith('panic:')).pop() || String(e.message || e)).replace(/^panic: /, '');
    try { await fresh(); replay() } catch { }
    postMessage({ id, status: 500, text: JSON.stringify({ error: 'fsmx failed on this request: ' + why }), trapped: true, mem: call ? call.memory.buffer.byteLength : 0 });
  }
}
