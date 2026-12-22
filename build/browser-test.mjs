// End-to-end test of the hosted version in headless Chrome, through the DevTools protocol.
//
//   TAGS=fsmxpanic OUT=/tmp/site-test build/site.sh
//   CHROME=/path/to/chrome node build/browser-test.mjs /tmp/site-test
//
// Needs a site built with TAGS=fsmxpanic for the crash-recovery check.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';

const dir = process.argv[2];
const CHROME = process.env.CHROME || 'google-chrome';
if (!dir) { console.error('usage: node build/browser-test.mjs SITE_DIR'); process.exit(2) }
const example = fs.readFileSync(new URL('../example.json', import.meta.url), 'utf8');

// Static server with the content types GitHub Pages uses.
const types = { '.html': 'text/html', '.js': 'text/javascript', '.wasm': 'application/wasm', '.json': 'application/json', '.woff2': 'font/woff2' };
const server = http.createServer((q, r) => {
  const f = path.join(dir, decodeURIComponent(new URL(q.url, 'http://x').pathname).replace(/\/$/, '/index.html'));
  if (!f.startsWith(path.resolve(dir)) || !fs.existsSync(f)) { r.writeHead(404); return r.end() }
  r.writeHead(200, { 'content-type': types[path.extname(f)] || 'application/octet-stream' });
  fs.createReadStream(f).pipe(r);
}).listen(0, '127.0.0.1');
await new Promise(r => server.on('listening', r));
const url = `http://127.0.0.1:${server.address().port}/`;

// Chrome.
const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'fsmx-chrome-'));
const chrome = spawn(CHROME, ['--headless=new', '--no-sandbox', '--remote-debugging-port=0', '--user-data-dir=' + profile, '--no-first-run', '--window-size=1400,900', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
const wsUrl = await new Promise((res, rej) => {
  let e = '';
  chrome.stderr.on('data', d => { e += d; const m = e.match(/ws:\/\/\S+/); if (m) res(m[0]) });
  chrome.on('exit', c => rej(Error('chrome exited ' + c + '\n' + e)));
  setTimeout(() => rej(Error('chrome did not start\n' + e)), 20000);
});
const targets = await (await fetch(wsUrl.replace('ws://', 'http://').replace(/\/devtools.*/, '/json/list'))).json();
const sock = new WebSocket(targets.find(t => t.type === 'page').webSocketDebuggerUrl);
await new Promise(r => sock.onopen = r);
let n = 0;
const waiting = new Map(), logs = [];
sock.onmessage = ({ data }) => {
  const m = JSON.parse(data);
  if (m.id) return waiting.get(m.id)?.(m);
  if (m.method === 'Runtime.exceptionThrown') logs.push('exception: ' + (m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text));
  if (m.method === 'Runtime.consoleAPICalled' && /error|warn/.test(m.params.type)) logs.push(m.params.type + ': ' + m.params.args.map(a => a.value ?? a.description).join(' '));
};
const send = (method, params = {}) => new Promise(r => { const id = ++n; waiting.set(id, r); sock.send(JSON.stringify({ id, method, params })) })
  .then(m => { if (m.error) throw Error(method + ': ' + m.error.message); return m.result });
const run = async expr => {
  const r = await send('Runtime.evaluate', { expression: `(async()=>{${expr}})()`, awaitPromise: true, returnByValue: true });
  if (r.exceptionDetails) throw Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
  return r.result.value;
};
const until = async (expr, ms = 30000) => {
  const t = Date.now();
  for (; ;) {
    if (await run('return !!(' + expr + ')').catch(() => false)) return Date.now() - t;
    if (Date.now() - t > ms) throw Error('timed out waiting for ' + expr);
    await new Promise(r => setTimeout(r, 25));
  }
};
const settled = 'self.__t&&__t.M&&__t.G&&document.getElementById("msg").hidden';

let failed = 0;
async function check(name, f) {
  const t = Date.now();
  try { const note = await f(); console.log(`ok   ${name} (${Date.now() - t} ms)${note ? ': ' + note : ''}`) }
  catch (e) { failed++; console.log(`FAIL ${name}: ${e.message}`) }
}
const expect = (c, m) => { if (!c) throw Error(m) };

try {
  await send('Runtime.enable');
  await send('Page.enable');
  await send('Page.addScriptToEvaluateOnNewDocument', { source: 'self.__csp=[];addEventListener("securitypolicyviolation",e=>__csp.push(e.violatedDirective+" "+e.blockedURI))' });
  await send('Page.navigate', { url });

  await check('starts empty and asks for a file', async () => {
    const ms = await until('document.getElementById("dOpen").open');
    const n = await run('return (await fsmxStatic.then(s=>s.api("machines"))).list.length');
    expect(n === 0, n + ' machines listed');
    return `${ms} ms after navigation`;
  });

  await check('loads files like a drop, lays them out, lists versions', async () => {
    const v8 = example.replace('"version": 7', '"version": 8').replaceAll('IDENTITY_CONFIRMED', 'IDENTITY_OK');
    await run(`await self.fsmxS.add([new File([${JSON.stringify(example)}],'a.json'),new File([${JSON.stringify(v8)}],'b.json')])`);
    await until(settled + '&&!document.getElementById("mach").hidden');
    const opts = await run('return [...document.querySelectorAll("#mach option")].map(o=>o.textContent)');
    expect(opts.length === 2 && opts.every(o => /\((a|b)\.json\)$/.test(o)), 'options: ' + opts);
    return opts.join(', ');
  });

  await check('compare two versions', async () => {
    const d = await run(`const l=(await fsmxStatic.then(s=>s.api('machines'))).list;const k=Object.fromEntries(l.map(m=>[m.file,m.key]));const d=await fsmxStatic.then(s=>s.api('diff?a='+k['a.json']+'&b='+k['b.json']));return d.states.length+' state changes, '+d.ts.length+' transition changes'`);
    expect(!d.startsWith('0 state'), d);
    return d;
  });

  await check('path view', async () => {
    await run('__t.setView("path")');
    await until(settled);
    return run('return document.getElementById("bar").textContent.replace(/\\s+/g," ").slice(0,80)');
  });

  await check('a newer layout cancels an older one', async () => {
    const r = await run(`
      const s=await fsmxStatic, big={id:'root',layoutOptions:{'elk.algorithm':'layered'},children:[],edges:[]};
      for(let i=0;i<400;i++){big.children.push({id:'n'+i,width:150,height:40});for(const j of [0,1,2,3])if(i!==j)big.edges.push({id:'e'+i+'_'+j,sources:['n'+i],targets:['n'+j],labels:[{text:'x',width:60,height:19}]})}
      const t0=performance.now(),slow=s.layout(big,1e9).then(()=>'finished',e=>e.message);
      await new Promise(r=>setTimeout(r,300));
      const fast=await s.layout({id:'root',children:[{id:'a',width:10,height:10}],edges:[]},1e9+1);
      return [await slow, Math.round(performance.now()-t0), fast.children.length]`);
    expect(r[0] === 'superseded' && r[2] === 1, JSON.stringify(r));
    return `old job ${r[0]}, new one done ${r[1]} ms after the old one started`;
  });

  await check('page stays responsive during a long layout', async () => {
    const lag = await run(`
      const s=await fsmxStatic, g={id:'root',layoutOptions:{'elk.algorithm':'layered'},children:[],edges:[]};
      for(let i=0;i<150;i++){g.children.push({id:'m'+i,width:150,height:40});for(const d of [1,2,7])g.edges.push({id:'f'+i+'_'+d,sources:['m'+i],targets:['m'+((i+d)%150)]})}
      let worst=0,last=performance.now(),on=true;(function tick(){const n=performance.now();worst=Math.max(worst,n-last);last=n;if(on)setTimeout(tick,10)})();
      await s.layout(g,2e9);on=false;return Math.round(worst)`);
    expect(lag < 250, 'main thread blocked for ' + lag + ' ms');
    return `longest main-thread gap ${lag} ms`;
  });

  await check('source index links actions to classes', async () => {
    const r = await run(`const s=await fsmxStatic;return (await s.api('source',JSON.stringify({files:[{path:'/src/CheckDocumentAction.java',text:'package x;\\npublic class CheckDocumentAction {}'}]}))).classes`);
    expect(r === 1, 'classes ' + r);
    const src = await run(`const s=await fsmxStatic,l=(await s.api('machines')).list;const m=await s.api('machine?key='+l[0].key);return m.states.flatMap(x=>x.entry).find(a=>a.name==='CheckDocumentAction')?.src`);
    expect(src === '/src/CheckDocumentAction.java:2', 'src ' + src);
    return src;
  });

  await check('survives a crash in fsmx.wasm and keeps what was loaded', async () => {
    const r = await run(`const s=await fsmxStatic;const before=(await s.api('machines')).list.map(m=>m.key).join();
      let err='';try{await s.api('panic','')}catch(e){err=e.message}
      const after=(await s.api('machines')).list.map(m=>m.key).join();return [err,before===after,after.split(',').length]`);
    expect(/fsmx failed on this request: assignment to entry in nil map/.test(r[0]), 'error: ' + r[0]);
    expect(r[1], 'loaded files lost after the crash');
    return `${r[0]}; ${r[2]} configurations still loaded`;
  });

  await check('no request leaves the origin (Content-Security-Policy)', async () => {
    const v = await run('return __csp');
    expect(!v.length, v.join('; '));
    const cross = await run(`try{await fetch('https://example.com/');return 'allowed'}catch{return 'blocked'}`);
    expect(cross === 'blocked', 'cross-origin fetch ' + cross);
    return 'cross-origin fetch blocked';
  });

  await check('no errors in the console', async () => {
    const bad = logs.filter(l => !/Content Security Policy|example\.com|ERR_BLOCKED/.test(l));
    expect(!bad.length, bad.join('\n'));
  });
} finally {
  chrome.kill();
  server.close();
  fs.rmSync(profile, { recursive: true, force: true });
}
console.log(failed ? `${failed} checks failed` : 'All browser checks passed');
process.exit(failed ? 1 : 0);
