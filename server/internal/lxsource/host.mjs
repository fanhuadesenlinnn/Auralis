// Auralis LX custom-source host.
// Reads one JSON request from stdin, runs an LX Music "custom source" JS
// script inside a vm context with a minimal globalThis.lx implementation and
// writes one JSON result line prefixed by __LX_RESULT__ on stdout.
import vm from 'node:vm';
import crypto from 'node:crypto';
import zlib from 'node:zlib';
import { searchBuiltin, BUILTIN_SOURCES } from './builtin_search.mjs';

const input = JSON.parse(await new Promise((resolve) => {
  let data = '';
  process.stdin.setEncoding('utf8');
  process.stdin.on('data', (c) => { data += c; });
  process.stdin.on('end', () => resolve(data || '{}'));
}));

if (input.mode === 'builtin_search') {
  try {
    const list = input.source && input.source !== 'all' ? [input.source] : BUILTIN_SOURCES;
    const out = await Promise.all(list.map(async (s) => {
      try { return await searchBuiltin(s, String(input.query || ''), Number(input.page) || 1, Number(input.limit) || 30); }
      catch (e) { return { source: s, list: [], total: 0, allPage: 0, limit: input.limit || 30, error: (e && e.message) || String(e) }; }
    }));
    await emit({ ok: true, result: out });
  } catch (e) { await emit({ ok: false, error: (e && e.stack) || String(e) }); }
  process.exit(0);
}

async function emit(obj) {
  const line = '__LX_RESULT__' + JSON.stringify(obj) + '\n';
  // wait for the pipe to flush; process.exit right after write truncates >64KB output
  await new Promise((resolve) => process.stdout.write(line, resolve));
}

const EVENT_NAMES = { request: 'request', inited: 'inited', updateAlert: 'updateAlert', showConfigView: 'showConfigView' };
let initedData = null;
let requestHandler = null;
const silentConsole = {
  log: (...a) => process.stderr.write('[lx] ' + a.map(String).join(' ') + '\n'),
  info: (...a) => process.stderr.write('[lx] ' + a.map(String).join(' ') + '\n'),
  warn: (...a) => process.stderr.write('[lx] ' + a.map(String).join(' ') + '\n'),
  error: (...a) => process.stderr.write('[lx] ' + a.map(String).join(' ') + '\n'),
  debug: () => {},
};

const timeoutMs = Math.min(Math.max(Number(input.timeoutMs) || 12000, 2000), 25000);
function requestImpl(url, options, callback) {
  let aborted = false;
  const ctrl = new AbortController();
  const reqTimeout = Number(options?.timeout) > 0 ? Number(options.timeout) : timeoutMs;
  const timer = setTimeout(() => ctrl.abort(), Math.min(Math.max(reqTimeout, 1000), 25000));
  (async () => {
    try {
      if (aborted) return;
      let body = options?.body;
      const headers = Object.assign({ 'User-Agent': 'Mozilla/5.0 (Auralis LX source host)', 'Accept': '*/*' }, options?.headers || {});
      if (options?.form && typeof options.form === 'object') {
        body = new URLSearchParams(options.form).toString();
        if (!Object.keys(headers).some((k) => k.toLowerCase() === 'content-type')) headers['Content-Type'] = 'application/x-www-form-urlencoded';
      }
      if (options?.formData && typeof options.formData === 'object') {
        const fd = new FormData();
        for (const [k, v] of Object.entries(options.formData)) fd.append(k, v);
        body = fd;
      }
      if (body && typeof body === 'object' && !(body instanceof FormData)) body = JSON.stringify(body);
      const res = await fetch(url, { method: (options?.method || 'GET').toUpperCase(), headers, body, signal: ctrl.signal, redirect: 'follow' });
      let text = await res.text();
      // Compatibility: oiapi.net/api/Music_163 now returns data.items[] instead of data.url.
      // Fold the first item back so scripts reading data.url keep working.
      let parsedBody = text;
      const ct = String(res.headers.get('content-type') || '').toLowerCase();
      if (ct.includes('json') || text.trimStart().startsWith('{') || text.trimStart().startsWith('[')) {
        try {
          const j = JSON.parse(text);
          if (j && j.code === 0 && j.data && Array.isArray(j.data.items) && j.data.items[0] && !j.data.url) {
            j.data = j.data.items[0] || j.data;
            text = JSON.stringify(j);
          }
          if (ct.includes('json')) {
            parsedBody = j;
          }
        } catch {}
      }
      const h = {};
      for (const [k, v] of res.headers.entries()) h[k] = v;
      const resp = { statusCode: res.status, status: res.status, headers: h, body: parsedBody, raw: text };
      if (typeof callback === 'function') callback(null, resp, parsedBody);
    } catch (e) {
      if (typeof callback === 'function') callback(e, null, null);
    } finally {
      clearTimeout(timer);
    }
  })();
  return () => { aborted = true; ctrl.abort(); };
}

const lx = {
  version: '2.0.0',
  env: 'desktop',
  currentScriptInfo: { name: '', description: '', version: '', author: '', homepage: '', rawScript: String(input.code || '') },
  EVENT_NAMES,
  on(eventName, handler) {
    if (eventName === EVENT_NAMES.request && typeof handler === 'function') requestHandler = handler;
  },
  send(eventName, data) {
    if (eventName === EVENT_NAMES.inited) initedData = data;
  },
  request: requestImpl,
  utils: {
    buffer: {
      from: (data, enc) => Buffer.from(data, enc),
      bufToString: (buf, format) => Buffer.from(buf).toString(format || 'utf8'),
    },
    crypto: {
      md5: (str) => crypto.createHash('md5').update(String(str)).digest('hex'),
      randomBytes: (size) => crypto.randomBytes(Number(size) || 8).toString('hex'),
      aesEncrypt: (buffer, mode, key, iv) => {
        try {
          const algo = String(mode || 'aes-128-cbc').toLowerCase();
          const c = crypto.createCipheriv(algo, Buffer.from(key), iv ? Buffer.from(iv) : null);
          return Buffer.concat([c.update(Buffer.from(buffer)), c.final()]);
        } catch { return Buffer.alloc(0); }
      },
      rsaEncrypt: (buffer, key) => crypto.publicEncrypt(String(key), Buffer.from(buffer)),
    },
    zlib: {
      inflate: (buf) => new Promise((resolve, reject) => zlib.inflate(buf, (e, out) => e ? reject(e) : resolve(out))),
      deflate: (buf) => new Promise((resolve, reject) => zlib.deflate(buf, (e, out) => e ? reject(e) : resolve(out))),
      inflateRaw: (buf) => new Promise((resolve, reject) => zlib.inflateRaw(buf, (e, out) => e ? reject(e) : resolve(out))),
      deflateRaw: (buf) => new Promise((resolve, reject) => zlib.deflateRaw(buf, (e, out) => e ? reject(e) : resolve(out))),
    },
  },
};

const ctx = {
  console: silentConsole,
  setTimeout, clearTimeout, setInterval, clearInterval,
  URL, URLSearchParams, TextEncoder, TextDecoder, Buffer, AbortController, FormData, Headers, Request, Response,
  lx,
};
ctx.globalThis = ctx;
ctx.window = ctx;
ctx.self = ctx;

try {
  vm.createContext(ctx);
  new vm.Script(String(input.code || ''), { filename: 'lx-source.js' }).runInContext(ctx, { timeout: 8000 });
  await new Promise((r) => setImmediate(r));
  if (input.mode === 'probe') {
    if (!initedData || !initedData.sources) throw new Error('script did not send inited event');
    await emit({ ok: true, sources: initedData.sources, openDevTools: !!initedData.openDevTools });
    process.exit(0);
  }
  if (input.mode === 'request') {
    if (!requestHandler) throw new Error('script has no request handler');
    const result = await requestHandler({ source: input.source, action: input.action, info: input.info });
    await emit({ ok: true, result: result === undefined ? null : result });
    process.exit(0);
  }
  throw new Error('unknown mode: ' + input.mode);
} catch (e) {
  await emit({ ok: false, error: (e && e.message) || String(e) });
  process.exit(0);
}
