// Checks that the hosted version answers exactly like the local server.
// Sends the same requests to a native fsmx server and to fsmx.wasm, and compares the JSON.
//
//   node build/conformance.mjs ./fsmx site/fsmx.wasm
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { instantiate } from '../web/static/runtime.js';

const [bin, wasm] = process.argv.slice(2);
if (!bin || !wasm) { console.error('usage: node build/conformance.mjs FSMX_BINARY FSMX_WASM'); process.exit(2) }
const root = path.dirname(new URL(import.meta.url).pathname);

// Fixtures: the example, a changed copy (for diff and reload), a broken file, and a larger
// generated machine with common transitions and hubs.
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'fsmx-conf-'));
const example = fs.readFileSync(path.join(root, '..', 'example.json'), 'utf8');
const big = (() => {
  const st = [], tr = [];
  for (let i = 0; i < 120; i++) {
    st.push({ type: i % 5 ? 'SimpleState' : 'ActionState', id: `P${i % 6}_S${i}`, dossierStatus: i % 9 ? undefined : 'OPEN', entryActions: i % 5 ? [] : [{ type: 'SetContextMapAction', variables: { NEXT: `P0_S${(i + 3) % 120}` } }] });
    for (const d of [1, 2, 11]) tr.push({ source: `P${i % 6}_S${i}`, target: `P${(i + d) % 6}_S${(i + d) % 120}`, event: `go${d}` });
  }
  return JSON.stringify({ id: 'BIG', version: 3, initialState: 'P0_S0', endStates: ['P5_S119'], states: st, transitions: tr,
    commonTransitions: [{ sourceList: ['P1_S1', 'P2_S2', 'P3_S3'], target: 'P5_S119', event: 'abort' }, { target: 'P0_S0', event: 'nosource' }] }, null, 1);
})();
const files = {
  'a.json': example,
  'b.json': example.replace('"version": 7', '"version": 8').replaceAll('IDENTITY_CONFIRMED', 'IDENTITY_OK'),
  'big.json': big,
  'broken.json': '{"id": "X", "states": [',
};
for (const [n, t] of Object.entries(files)) fs.writeFileSync(path.join(dir, n), t);
const paths = Object.keys(files).map(n => path.join(dir, n));

// Native server.
const srv = spawn(bin, ['-no-open', '-addr', '127.0.0.1:0', ...paths], { stdio: ['ignore', 'pipe', 'pipe'] });
const base = await new Promise((res, rej) => {
  let out = '';
  srv.stdout.on('data', d => { out += d; const m = out.match(/running at (http:\/\/\S+)/); if (m) res(m[1] + '/api/') });
  srv.on('exit', c => rej(Error('fsmx exited with ' + c)));
  setTimeout(() => rej(Error('fsmx did not start')), 15000);
});
const native = async (method, target, body) => {
  const r = await fetch(base + target, method === 'POST' ? { method, body } : {});
  return { status: r.status, text: await r.text() };
};

// WebAssembly, loaded the way the site loads it.
const call = await instantiate(await WebAssembly.compile(fs.readFileSync(wasm)), () => { });
call('POST', 'load', JSON.stringify({ files: paths.map(p => ({ path: p, text: fs.readFileSync(p, 'utf8') })), explicit: true }));
const web = async (m, t, b) => call(m, t, b);

let failed = 0, checked = 0;
async function same(label, method, target, body) {
  const [a, b] = await Promise.all([native(method, target, body), web(method, target, body)]);
  const ja = JSON.stringify(JSON.parse(a.text)), jb = JSON.stringify(JSON.parse(b.text));
  checked++;
  if (a.status !== b.status || ja !== jb) {
    failed++;
    let i = 0; while (ja[i] === jb[i]) i++;
    console.log(`DIFF ${label}: status ${a.status}/${b.status}\n  native: …${ja.slice(Math.max(0, i - 60), i + 80)}\n  wasm:   …${jb.slice(Math.max(0, i - 60), i + 80)}`);
  }
  return JSON.parse(a.text);
}

// A layout graph shaped like the ones index.html sends, with labels and optional groups.
function graph(m, dirn, grouped) {
  const lay = { 'elk.algorithm': 'layered', 'elk.direction': dirn, 'elk.edgeRouting': 'ORTHOGONAL', 'elk.hierarchyHandling': 'INCLUDE_CHILDREN', 'elk.layered.spacing.nodeNodeBetweenLayers': '56', 'elk.spacing.nodeNode': '30', 'elk.spacing.edgeNode': '18', 'elk.spacing.edgeEdge': '12', 'elk.layered.spacing.edgeNodeBetweenLayers': '18', 'elk.spacing.componentComponent': '50', 'elk.json.shapeCoords': 'ROOT', 'elk.json.edgeCoords': 'ROOT', 'elk.layered.nodePlacement.strategy': 'NETWORK_SIMPLEX', 'elk.layered.cycleBreaking.strategy': 'MODEL_ORDER' };
  const node = s => ({ id: s.id, width: 40 + s.id.length * 8, height: 46, ...(s.id === m.init && { layoutOptions: { 'elk.layered.layering.layerConstraint': 'FIRST' } }) });
  const groups = new Map();
  for (const s of m.states) { const g = grouped ? s.id.split('_')[0] : ''; (groups.get(g) || groups.set(g, []).get(g)).push(s) }
  const children = grouped
    ? [...groups].map(([g, ss]) => ({ id: 'b:' + g, layoutOptions: { 'elk.padding': '[top=44,left=20,bottom=20,right=20]' }, children: ss.map(node) }))
    : m.states.map(node);
  const edges = m.ts.filter(t => t.tgt).flatMap(t => t.src.map(s => ({ id: `e${t.i}_${s}`, sources: [s], targets: [t.tgt], labels: [{ text: 'x', width: (t.evt || 'no event').length * 7.3 + 8, height: 19 }] })));
  return JSON.stringify({ id: 'root', layoutOptions: lay, children, edges });
}

try {
  const list = await same('machines', 'GET', 'machines');
  for (const e of list.list) {
    const m = await same('machine ' + e.id + ' v' + e.version, 'GET', 'machine?key=' + e.key);
    const ends = m.ends.length ? m.ends : m.states.slice(-1).map(s => s.id);
    for (const to of ends.slice(0, 3)) for (const common of ['true', 'false'])
      await same(`paths ${e.id} ${m.init}->${to} common=${common}`, 'GET', `paths?key=${e.key}&from=${m.init}&to=${to}&common=${common}`);
    for (const [d, g] of [['DOWN', false], ['RIGHT', false], ['DOWN', true]])
      await same(`layout ${e.id} ${d}${g ? ' grouped' : ''}`, 'POST', 'layout', graph(m, d, g));
  }
  const byFile = Object.fromEntries(list.list.map(e => [path.basename(e.file), e.key]));
  await same('diff a->b', 'GET', `diff?a=${byFile['a.json']}&b=${byFile['b.json']}`);
  await same('diff a->big', 'GET', `diff?a=${byFile['a.json']}&b=${byFile['big.json']}`);
  await same('open', 'POST', 'open', files['b.json']);
  await same('open invalid', 'POST', 'open', '{"id": 1, ');
  await same('machine unknown key', 'GET', 'machine?key=nope');
  await same('layout invalid', 'POST', 'layout', '{"id":"root","children":[{"id":"a"},{"id":"a"}]}');
  await same('unknown route', 'GET', 'nope');
} finally {
  srv.kill();
  fs.rmSync(dir, { recursive: true, force: true });
}
console.log(failed ? `${failed} of ${checked} answers differ` : `All ${checked} answers are identical`);
process.exit(failed ? 1 : 0);
