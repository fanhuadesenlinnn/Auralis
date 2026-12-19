// Auralis LX custom-source host.
// Reads one JSON request from stdin, runs an LX Music "custom source" JS
// script inside a vm context with a minimal globalThis.lx implementation and
// writes one JSON result line prefixed by __LX_RESULT__ on stdout.
import vm from 'node:vm';
import crypto from 'node:crypto';
import zlib from 'node:zlib';

const input = JSON.parse(await new Promise((resolve) => {
  let data = '';
  process.stdin.setEncoding('utf8');
  process.stdin.on('data', (c) => { data += c; });
  process.stdin.on('end', () => resolve(data || '{}'));
}));

function emit(obj) {
  process.stdout.write('__LX_RESULT__' + JSON.stringify(obj) + '\n');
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

function requestImpl(url, options, callback) {
  let aborted = false;
  const ctrl = new AbortController();
  const timeout = Number(options?.timeout) > 0 ? Number(options.timeout) : 15000;
  const timer = setTimeout(() => ctrl.abort(), Math.min(Math.max(timeout, 1000), 30000));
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
      const text = await res.text();
      const h = {};
      for (const [k, v] of res.headers.entries()) h[k] = v;
      const resp = { statusCode: res.status, status: res.status, headers: h, body: text };
      if (typeof callback === 'function') callback(null, resp, text);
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
  currentScriptInfo: { name: '', description: '', version: '', author: '', homepage: '', rawScript: '' },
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
    emit({ ok: true, sources: initedData.sources, openDevTools: !!initedData.openDevTools });
    process.exit(0);
  }
  if (input.mode === 'request') {
    if (!requestHandler) throw new Error('script has no request handler');
    const result = await requestHandler({ source: input.source, action: input.action, info: input.info });
    emit({ ok: true, result: result === undefined ? null : result });
    process.exit(0);
  }
  throw new Error('unknown mode: ' + input.mode);
} catch (e) {
  emit({ ok: false, error: (e && (e.stack || e.message)) || String(e) });
  process.exit(0);
}
