// Runs fsmx.wasm (cmd/fsmx-wasm): a minimal WASI preview 1 host plus the request interface.
// Used by worker.js in the browser and by build/bench.mjs under Node.

const enc = new TextEncoder(), dec = new TextDecoder();
const ENOSYS = 52, EBADF = 8;

// Only what the Go/TinyGo runtimes touch without files: clocks, randomness, stdout/stderr,
// empty args and environment. Anything else fails cleanly with ENOSYS.
function wasi(getMemory, log) {
  const view = () => new DataView(getMemory().buffer);
  const out = { 1: '', 2: '' };
  const host = {
    fd_write(fd, iovs, n, written) {
      if (fd !== 1 && fd !== 2) return EBADF;
      const v = view(), mem = new Uint8Array(getMemory().buffer);
      let total = 0;
      for (let i = 0; i < n; i++) {
        const p = v.getUint32(iovs + i * 8, true), l = v.getUint32(iovs + i * 8 + 4, true);
        out[fd] += dec.decode(mem.subarray(p, p + l));
        total += l;
      }
      let nl;
      while ((nl = out[fd].indexOf('\n')) >= 0) { log(fd, out[fd].slice(0, nl)); out[fd] = out[fd].slice(nl + 1) }
      v.setUint32(written, total, true);
      return 0;
    },
    random_get(p, l) { crypto.getRandomValues(new Uint8Array(getMemory().buffer, p, l)); return 0 },
    clock_time_get(id, _precision, p) {
      const ns = id === 0 ? BigInt(Date.now()) * 1000000n : BigInt(Math.round(performance.now() * 1e6));
      view().setBigUint64(p, ns, true);
      return 0;
    },
    clock_res_get(_id, p) { view().setBigUint64(p, 1000n, true); return 0 },
    args_sizes_get(c, s) { const v = view(); v.setUint32(c, 0, true); v.setUint32(s, 0, true); return 0 },
    environ_sizes_get(c, s) { const v = view(); v.setUint32(c, 0, true); v.setUint32(s, 0, true); return 0 },
    args_get() { return 0 },
    environ_get() { return 0 },
    fd_fdstat_get(fd, p) { if (fd > 2) return EBADF; const v = view(); v.setUint8(p, 2); v.setUint16(p + 2, 0, true); v.setBigUint64(p + 8, 0n, true); v.setBigUint64(p + 16, 0n, true); return 0 },
    fd_prestat_get() { return EBADF },
    sched_yield() { return 0 },
    proc_exit(code) { throw new Error('fsmx.wasm exited with code ' + code) },
  };
  return host;
}

// instantiate returns call(method, target, body) -> {status, text}, given a compiled WebAssembly.Module.
export async function instantiate(module, log = (fd, line) => (fd === 2 ? console.error : console.log)('[fsmx.wasm] ' + line)) {
  let memory = null;
  const host = wasi(() => memory, log), imports = {};
  for (const imp of WebAssembly.Module.imports(module)) {
    if (imp.kind !== 'function') continue;
    (imports[imp.module] ||= {})[imp.name] = host[imp.name] || (() => ENOSYS);
  }
  const instance = await WebAssembly.instantiate(module, imports), x = instance.exports;
  memory = x.memory;
  if (x._initialize) x._initialize();
  const call = (method, target, body = '') => {
    const head = enc.encode(method + ' ' + target + '\n');
    const data = typeof body === 'string' ? enc.encode(body) : body;
    const p = x.fsmx_alloc(head.length + data.length);
    const mem = new Uint8Array(memory.buffer);
    mem.set(head, p);
    mem.set(data, p + head.length);
    const status = x.fsmx_call();
    const op = x.fsmx_out_ptr(), ol = x.fsmx_out_len();
    return { status, text: dec.decode(new Uint8Array(memory.buffer, op, ol)) };
  };
  call.memory = memory;
  return call;
}
