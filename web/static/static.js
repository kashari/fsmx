// The hosted-site backend. index.html calls api() and layout() here instead of the local
// server; everything runs in this tab as WebAssembly (cmd/fsmx-wasm) and nothing is uploaded.
//
//   store worker     one fsmx.wasm instance holding the loaded configurations (app.Store)
//   layout workers   up to two more instances, so both directions of a layout run in parallel;
//                    stale work is cancelled by terminating the worker
//   files            folders and files the user opens or drops; where the browser has the
//                    File System Access API (Chrome, Edge) they are watched and reloaded
const V = '__V__';
const at = p => new URL(p + '?v=' + V, import.meta.url);
const SKIP = new Set(['.git', 'node_modules', 'target', 'build', '.gradle', '.idea']);
const hooks = () => self.__fsmx;
const toast = m => hooks()?.toast(m);

/* ---------- workers ---------- */
const modP = (async () => {
  if (typeof WebAssembly != 'object' || typeof Worker != 'function') throw Error('This browser can’t run fsmx: it needs WebAssembly and Web Workers.');
  const r = await fetch(at('fsmx.wasm'));
  if (!r.ok) throw Error('fsmx.wasm could not be downloaded (' + r.status + '). Reload the page.');
  try { return await WebAssembly.compileStreaming(r.clone()) } catch { return WebAssembly.compile(await r.arrayBuffer()) }
})();

class Instance {
  constructor(module) {
    this.w = new Worker(at('worker.js'), { type: 'module' });
    this.n = 0; this.q = new Map(); this.job = null; this.mem = 0;
    this.ready = new Promise((res, rej) => {
      this.w.onmessage = ({ data }) => {
        if (!('ready' in data)) return;
        this.w.onmessage = e => this.reply(e.data);
        data.ready ? res() : rej(Error('fsmx could not start: ' + data.error));
      };
      this.w.onerror = e => rej(Error('fsmx could not start: ' + (e.message || 'this browser cannot run module workers')));
    });
    this.w.postMessage({ module });
  }
  reply(d) {
    const p = this.q.get(d.id);
    if (!p) return;
    this.q.delete(d.id);
    this.mem = d.mem || this.mem;
    p.res(d);
  }
  async send(method, target, body) {
    await this.ready;
    return new Promise((res, rej) => {
      const id = ++this.n;
      this.q.set(id, { res, rej });
      this.w.postMessage({ id, method, target, body });
    });
  }
  kill(why) {
    this.w.terminate();
    for (const p of this.q.values()) p.rej(Error(why));
    this.q.clear();
  }
}

const answer = d => {
  const j = JSON.parse(d.text);
  if (d.status >= 400) throw Error(j.error || 'Request failed');
  return j;
};

let module = null;
const init = (async () => {
  module = await modP;
  const store = new Instance(module);
  await store.ready;
  const ex = await fetch(at('example.json'));
  if (ex.ok) await store.send('POST', 'sample', await ex.text());
  await restore(store).catch(() => { });
  return store;
})();

/* ---------- api: what index.html fetches from the local server ---------- */
export async function api(p, body) {
  const store = await init;
  if (p === 'machines') await rescan(store);
  return answer(await store.send(body === undefined ? 'GET' : 'POST', p, body));
}

/* ---------- layout pool ---------- */
const POOL = Math.max(1, Math.min(2, (navigator.hardwareConcurrency || 2) - 1));
const RECYCLE = 512 << 20; // WebAssembly memory never shrinks: replace a worker that grew past this
const pool = [];
let queue = [], newest = -Infinity;
const cache = new Map();
let cached = 0;

async function digest(text) {
  if (!crypto.subtle) return text; // not a secure context: key on the text itself
  const h = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
  return String.fromCharCode(...new Uint8Array(h));
}

function pump() {
  while (queue.length) {
    let w = pool.find(w => !w.job);
    if (!w) {
      if (pool.length >= POOL) return;
      pool.push(w = new Instance(module));
    }
    const j = queue.shift();
    w.job = j;
    w.send('POST', 'layout', j.text).then(d => {
      w.job = null;
      if (w.mem > RECYCLE || d.trapped) { w.kill('recycled'); pool.splice(pool.indexOf(w), 1) }
      try { j.res(answer(d) && d.text) } catch (e) { j.rej(e) }
      pump();
    }, e => { j.rej(e); pump() });
  }
}

// layout(g, tag): tag is the page's render counter. A newer tag cancels older work.
export async function layout(g, tag = 0) {
  await init;
  const text = JSON.stringify(g), key = await digest(text);
  const hit = cache.get(key);
  if (hit !== undefined) { cache.delete(key); cache.set(key, hit); return JSON.parse(hit) }
  if (tag > newest) {
    newest = tag;
    queue = queue.filter(j => j.tag >= tag || (j.rej(Error('superseded')), false));
    for (const w of [...pool]) if (w.job && w.job.tag < tag) { const j = w.job; w.kill('superseded'); pool.splice(pool.indexOf(w), 1); j.rej(Error('superseded')) }
  }
  const out = await new Promise((res, rej) => { queue.push({ text, tag, res, rej }); pump() });
  cache.set(key, out);
  cached += out.length;
  for (const [k, v] of cache) { if (cache.size <= 200 && cached < 64 << 20) break; cache.delete(k); cached -= v.length }
  return JSON.parse(out);
}

/* ---------- files ---------- */
// path -> { handle | file, explicit, mod, size }. Handles are reread on every poll; plain
// File objects (browsers without the File System Access API) are read once.
const files = new Map();
const dirs = []; // FileSystemDirectoryHandle
let scanning = null;
const canWatch = 'showDirectoryPicker' in self;

async function walk(dir, prefix, out, want) {
  for await (const [name, h] of dir.entries()) {
    if (h.kind === 'directory') { if (!SKIP.has(name)) await walk(h, prefix + name + '/', out, want) }
    else if (want(name)) out.set(prefix + name, h);
  }
}
const isJSON = n => /\.json$/i.test(n);

// Bring the store in line with the disk: changed files are reloaded, missing ones forgotten.
function rescan(store) {
  return scanning ||= (async () => {
    try {
      const found = new Map();
      for (const d of dirs) {
        const got = new Map();
        try { await walk(d, d.name + '/', got, isJSON) } catch { continue } // permission gone or folder removed
        for (const [p, h] of got) found.set(p, { handle: h, explicit: false });
      }
      for (const [p, f] of files) if (f.handle && f.explicit) found.set(p, f);
      const load = { true: [], false: [] }, gone = [];
      for (const [p, f] of files) if (f.handle && !found.has(p)) gone.push(p);
      for (const [p, f] of found) {
        let file;
        try { file = await f.handle.getFile() } catch { if (files.has(p)) gone.push(p); continue }
        const old = files.get(p);
        if (old && old.mod === file.lastModified && old.size === file.size) continue;
        files.set(p, { ...f, mod: file.lastModified, size: file.size });
        load[f.explicit].push({ path: p, text: await file.text() });
      }
      for (const p of gone) files.delete(p);
      if (gone.length) await store.send('POST', 'forget', JSON.stringify({ paths: gone }));
      for (const k of ['true', 'false']) if (load[k].length) await store.send('POST', 'load', JSON.stringify({ files: load[k], explicit: k === 'true' }));
    } finally { scanning = null }
  })();
}

// Called by index.html with a FileList or the DataTransfer of a drop. The handles of a drop
// must be taken while the event runs, so this part is synchronous.
export function add(x) {
  const items = x.items ? [...x.items].filter(i => i.kind === 'file') : [];
  if (items.length && items[0].getAsFileSystemHandle) {
    const ps = items.map(i => i.getAsFileSystemHandle());
    return report(Promise.all(ps).then(hs => openHandles(hs.filter(Boolean))));
  }
  if (items.length && items[0].webkitGetAsEntry) {
    const es = items.map(i => i.webkitGetAsEntry()).filter(Boolean);
    return report(entries(es).then(fs => openFiles(fs)));
  }
  const list = [...(x.files || x)];
  return report(openFiles(list.map(f => ({ path: f.webkitRelativePath || f.name, file: f, explicit: !f.webkitRelativePath }))));
}

// Directory entries from a drop, for browsers without handles (Firefox, Safari).
async function entries(es, prefix = '') {
  const out = [];
  for (const e of es) {
    if (e.isFile) {
      if (prefix && !isJSON(e.name)) continue;
      out.push({ path: prefix + e.name, file: await new Promise((res, rej) => e.file(res, rej)), explicit: !prefix });
    } else if (e.isDirectory && !SKIP.has(e.name)) {
      const r = e.createReader(), kids = [];
      for (let b; (b = await new Promise((res, rej) => r.readEntries(res, rej))).length;) kids.push(...b);
      out.push(...await entries(kids, prefix + e.name + '/'));
    }
  }
  return out;
}

async function openHandles(hs) {
  const store = await init, before = new Set(files.keys());
  for (const h of hs) {
    if (h.kind === 'directory') { if (!dirs.some(d => d.name === h.name)) dirs.push(h) }
    else files.set(h.name, { handle: h, explicit: true });
  }
  save().catch(() => { });
  await rescan(store);
  return after(store, before, hs.map(h => h.name));
}

async function openFiles(list) {
  const store = await init, before = new Set(files.keys()), load = { true: [], false: [] };
  for (const f of list) {
    files.set(f.path, { file: f.file, explicit: f.explicit });
    load[f.explicit].push({ path: f.path, text: await f.file.text() });
  }
  for (const k of ['true', 'false']) if (load[k].length) await store.send('POST', 'load', JSON.stringify({ files: load[k], explicit: k === 'true' }));
  return after(store, before, [...new Set(list.map(f => f.path.split('/')[0]))]);
}

// Show the first configuration that was just added, and say what happened.
async function after(store, before, names) {
  const r = answer(await store.send('GET', 'machines'));
  const fresh = r.list.filter(m => !before.has(m.file) && files.has(m.file));
  const errs = Object.keys(r.errors || {}).filter(p => !before.has(p));
  const h = hooks();
  if (fresh.length) {
    h.close();
    await h.show((fresh.find(m => m.key === h.key) || fresh[0]).key);
    h.poll();
    toast(`Loaded ${fresh.length} configuration${fresh.length == 1 ? '' : 's'} from ${names.join(', ')}` + (canWatch && dirs.length + [...files.values()].filter(f => f.handle).length ? '. Changes on disk reload automatically.' : ''));
  } else if (errs.length) toast(errs.map(p => p.split('/').pop() + ': ' + r.errors[p]).join('; '));
  else toast('No state machine configurations were found in ' + names.join(', '));
}

function report(p) { return p.catch(e => { if (e.name !== 'AbortError') toast(e.message) }) }

/* ---------- remembered folders (Chrome, Edge) ---------- */
const db = () => new Promise((res, rej) => {
  const r = indexedDB.open('fsmx', 1);
  r.onupgradeneeded = () => r.result.createObjectStore('kv');
  r.onsuccess = () => res(r.result);
  r.onerror = () => rej(r.error);
});
async function kv(key, value) {
  const d = await db();
  return new Promise((res, rej) => {
    const t = d.transaction('kv', value === undefined ? 'readonly' : 'readwrite'), s = t.objectStore('kv');
    const r = value === undefined ? s.get(key) : s.put(value, key);
    r.onsuccess = () => res(r.result);
    r.onerror = () => rej(r.error);
  });
}
async function save() {
  if (!canWatch) return;
  await kv('opened', [...dirs, ...[...files.values()].filter(f => f.handle && f.explicit).map(f => f.handle)]);
}
let saved = [];
async function restore(store) {
  if (!canWatch) return;
  saved = (await kv('opened')) || [];
  if (!saved.length) return;
  const ok = await Promise.all(saved.map(h => h.queryPermission({ mode: 'read' }).catch(() => 'denied')));
  if (ok.every(x => x === 'granted')) {
    for (const h of saved) h.kind === 'directory' ? dirs.push(h) : files.set(h.name, { handle: h, explicit: true });
    saved = [];
    await rescan(store);
  }
}
async function reopen() {
  const ok = await Promise.all(saved.map(h => h.requestPermission({ mode: 'read' }).catch(() => 'denied')));
  const hs = saved.filter((h, i) => ok[i] === 'granted');
  saved = [];
  dialog();
  if (hs.length) await openHandles(hs);
}

/* ---------- Java/Kotlin sources ---------- */
async function sources() {
  let root, list = [];
  if (canWatch) {
    root = await self.showDirectoryPicker({ id: 'fsmx-src', mode: 'read' });
    const got = new Map();
    await walk(root, '', got, n => /\.(java|kt)$/.test(n));
    for (const [p, h] of got) list.push({ path: p, file: h });
  } else {
    const fs = await pickFolder();
    if (!fs.length) return;
    root = { name: fs[0].webkitRelativePath.split('/')[0] };
    for (const f of fs) {
      const rel = f.webkitRelativePath.split('/').slice(1);
      if (/\.(java|kt)$/.test(f.name) && !rel.some(x => SKIP.has(x))) list.push({ path: rel.join('/'), file: f });
    }
  }
  const k = 'fsmx.src:' + root.name;
  const base = prompt(`Where is “${root.name}” on this computer? fsmx uses it for the IntelliJ and VS Code links. Leave it empty to show file names only.`, localStorage.getItem(k) || '');
  if (base === null) return;
  localStorage.setItem(k, base);
  const prefix = base.trim() ? base.trim().replace(/[\\/]+$/, '') + '/' : root.name + '/';
  const out = [];
  for (const f of list) out.push({ path: prefix + f.path, text: await (f.file.getFile ? (await f.file.getFile()).text() : f.file.text()) });
  const store = await init;
  const r = answer(await store.send('POST', 'source', JSON.stringify({ files: out })));
  const h = hooks();
  h.close();
  if (h.key) await h.show(h.key, true);
  toast(`Linked ${r.classes} classes from ${list.length} files in ${root.name}`);
}

function pickFolder() {
  return new Promise(res => {
    const i = Object.assign(document.createElement('input'), { type: 'file', webkitdirectory: true, multiple: true });
    i.onchange = () => res([...i.files]);
    i.oncancel = () => res([]);
    i.click();
  });
}
async function openFolder() {
  if (canWatch) return openHandles([await self.showDirectoryPicker({ id: 'fsmx', mode: 'read' })]);
  const fs = (await pickFolder()).filter(f => isJSON(f.name) && !f.webkitRelativePath.split('/').some(x => SKIP.has(x)));
  if (fs.length) return openFiles(fs.map(f => ({ path: f.webkitRelativePath, file: f, explicit: false })));
}
async function openFilePicker() {
  if (!('showOpenFilePicker' in self)) return document.getElementById('file').click();
  return openHandles(await self.showOpenFilePicker({ id: 'fsmx', multiple: true, types: [{ description: 'JSON', accept: { 'application/json': ['.json'] } }] }));
}

/* ---------- the Open dialog ---------- */
function dialog() {
  const $ = i => document.getElementById(i), d = $('dOpen');
  d.querySelector('p').textContent = 'Everything stays in this browser tab: fsmx runs here as WebAssembly and uploads nothing.';
  const names = saved.map(h => h.name).join(', ');
  $('drop').innerHTML = `<div class="row" style="justify-content:center;flex-wrap:wrap">
      ${saved.length ? `<button class="main" id="sReopen">Reopen ${names.replace(/[&<>"]/g, c => '&#' + c.charCodeAt(0) + ';')}</button>` : ''}
      <button class="${saved.length ? '' : 'main'}" id="sFolder">Open a folder</button><button id="sFiles">Choose files</button></div>
    <p class="muted">or drop files or a folder anywhere on this page. ${canWatch ? 'Opened files reload when they change on disk.' : 'This browser can’t watch files: open them again after a change.'}</p>
    <p class="muted" style="margin-bottom:0"><button id="sSrc">Link Java/Kotlin sources…</button> to show where each action is implemented.</p>`;
}
document.addEventListener('click', e => {
  const b = e.target.closest('button');
  const run = { sReopen: reopen, sFolder: openFolder, sFiles: openFilePicker, sSrc: sources }[b?.id];
  if (run) report(run());
});

const ready = document.readyState === 'loading' ? new Promise(r => addEventListener('DOMContentLoaded', r, { once: true })) : Promise.resolve();
ready.then(dialog);
init.then(() => ready).then(() => { if (saved.length) dialog() }, () => { });
self.fsmxS = { add };
