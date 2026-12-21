// Auralis LX custom-source host.
// Supports both one-shot mode (single JSON on stdin) and persistent --daemon
// mode (NDJSON request/response loop with cached VM script contexts for high
// throughput without repeated Node.js cold starts).
import vm from 'node:vm';
import crypto from 'node:crypto';
import zlib from 'node:zlib';
import readline from 'node:readline';
import { searchBuiltin, BUILTIN_SOURCES } from './builtin_search.mjs';

const EVENT_NAMES = { request: 'request', inited: 'inited', updateAlert: 'updateAlert', showConfigView: 'showConfigView' };
const silentConsole = {
  log: (...a) => process.stderr.write('[lx] ' + a.map(String).join(' ') + '\n'),
  info: (...a) => process.stderr.write('[lx] ' + a.map(String).join(' ') + '\n'),
  warn: (...a) => process.stderr.write('[lx] ' + a.map(String).join(' ') + '\n'),
  error: (...a) => process.stderr.write('[lx] ' + a.map(String).join(' ') + '\n'),
  debug: () => {},
};

function makeRequestImpl(defaultTimeoutMs) {
  return function requestImpl(url, options, callback) {
    let aborted = false;
    const ctrl = new AbortController();
    const reqTimeout = Number(options?.timeout) > 0 ? Number(options.timeout) : defaultTimeoutMs;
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
  };
}

// Cache compiled & initialized LX & MusicFree script contexts by SHA-256 of code in daemon mode.
const scriptCache = new Map();
const MAX_SCRIPT_CACHE = 24;

function putScriptCache(key, entry) {
  if (scriptCache.size >= MAX_SCRIPT_CACHE) {
    const oldest = scriptCache.keys().next().value;
    scriptCache.delete(oldest);
  }
  scriptCache.set(key, entry);
}

function makeAxiosShim(defaultTimeoutMs) {
  function buildURL(baseURL, url, params) {
    let full = String(url || '');
    if (baseURL && !/^https?:\/\//i.test(full)) {
      full = String(baseURL).replace(/\/+$/, '') + '/' + full.replace(/^\/+/, '');
    }
    if (params && typeof params === 'object') {
      const u = new URL(full);
      for (const [k, v] of Object.entries(params)) {
        if (v === undefined || v === null) continue;
        if (Array.isArray(v)) {
          for (const item of v) u.searchParams.append(k, String(item));
        } else {
          u.searchParams.set(k, String(v));
        }
      }
      full = u.toString();
    }
    return full;
  }

  function createInstance(defaults = {}) {
    async function request(urlOrConfig, maybeConfig) {
      let cfg;
      if (typeof urlOrConfig === 'string') {
        cfg = Object.assign({}, defaults, maybeConfig || {}, { url: urlOrConfig });
      } else {
        cfg = Object.assign({}, defaults, urlOrConfig || {});
      }
      const headers = Object.assign(
        { 'User-Agent': 'Mozilla/5.0 (Auralis MusicFree host)', 'Accept': '*/*' },
        defaults.headers || {},
        cfg.headers || {},
      );
      const method = String(cfg.method || 'GET').toUpperCase();
      const fullUrl = buildURL(cfg.baseURL, cfg.url, cfg.params);
      const reqTimeout = Number(cfg.timeout) > 0 ? Number(cfg.timeout) : defaultTimeoutMs;
      const ctrl = new AbortController();
      const timer = setTimeout(() => ctrl.abort(), Math.min(Math.max(reqTimeout, 1000), 25000));
      try {
        let body = cfg.data;
        if (body !== undefined && body !== null && method !== 'GET' && method !== 'HEAD') {
          if (typeof body === 'object' && !(body instanceof FormData) && !(body instanceof URLSearchParams) && !Buffer.isBuffer(body) && !(body instanceof Uint8Array)) {
            const ctKey = Object.keys(headers).find((k) => k.toLowerCase() === 'content-type');
            const ctVal = ctKey ? String(headers[ctKey]).toLowerCase() : '';
            if (ctVal.includes('application/x-www-form-urlencoded')) {
              body = new URLSearchParams(body).toString();
            } else {
              if (!ctKey) headers['Content-Type'] = 'application/json';
              body = JSON.stringify(body);
            }
          }
        } else {
          body = undefined;
        }
        const res = await fetch(fullUrl, { method, headers, body, signal: ctrl.signal, redirect: 'follow' });
        const respHeaders = {};
        for (const [k, v] of res.headers.entries()) respHeaders[k] = v;
        let data;
        if (cfg.responseType === 'arraybuffer') {
          data = await res.arrayBuffer();
        } else {
          const text = await res.text();
          if (cfg.responseType === 'text') {
            data = text;
          } else {
            const ct = String(res.headers.get('content-type') || '').toLowerCase();
            if (ct.includes('json') || text.trimStart().startsWith('{') || text.trimStart().startsWith('[')) {
              try { data = JSON.parse(text); } catch { data = text; }
            } else {
              data = text;
            }
          }
        }
        return { data, status: res.status, statusText: res.statusText, headers: respHeaders, config: cfg };
      } finally {
        clearTimeout(timer);
      }
    }

    const axios = function axios(urlOrConfig, maybeConfig) {
      return request(urlOrConfig, maybeConfig);
    };
    axios.request = request;
    axios.get = (url, cfg) => request(Object.assign({}, cfg, { method: 'GET', url }));
    axios.delete = (url, cfg) => request(Object.assign({}, cfg, { method: 'DELETE', url }));
    axios.head = (url, cfg) => request(Object.assign({}, cfg, { method: 'HEAD', url }));
    axios.post = (url, data, cfg) => request(Object.assign({}, cfg, { method: 'POST', url, data }));
    axios.put = (url, data, cfg) => request(Object.assign({}, cfg, { method: 'PUT', url, data }));
    axios.patch = (url, data, cfg) => request(Object.assign({}, cfg, { method: 'PATCH', url, data }));
    axios.create = (newDefaults) => createInstance(Object.assign({}, defaults, newDefaults || {}));
    axios.defaults = defaults;
    axios.default = axios;
    return axios;
  }

  return createInstance({});
}

function makeCryptoJSShim() {
  function toBuf(input) {
    if (Buffer.isBuffer(input)) return input;
    if (input && Buffer.isBuffer(input._buf)) return input._buf;
    if (input instanceof Uint8Array) return Buffer.from(input);
    return Buffer.from(String(input ?? ''), 'utf8');
  }
  function wrapBuf(buf) {
    return {
      _buf: buf,
      sigBytes: buf.length,
      toString(encoder) {
        if (encoder && typeof encoder.stringify === 'function') return encoder.stringify(this);
        return buf.toString('hex');
      },
    };
  }
  const enc = {
    Utf8: {
      parse: (s) => wrapBuf(Buffer.from(String(s ?? ''), 'utf8')),
      stringify: (wa) => toBuf(wa).toString('utf8'),
    },
    Hex: {
      parse: (s) => wrapBuf(Buffer.from(String(s ?? ''), 'hex')),
      stringify: (wa) => toBuf(wa).toString('hex'),
    },
    Base64: {
      parse: (s) => wrapBuf(Buffer.from(String(s ?? ''), 'base64')),
      stringify: (wa) => toBuf(wa).toString('base64'),
    },
    Latin1: {
      parse: (s) => wrapBuf(Buffer.from(String(s ?? ''), 'latin1')),
      stringify: (wa) => toBuf(wa).toString('latin1'),
    },
  };
  const hashFn = (alg) => (msg) => wrapBuf(crypto.createHash(alg).update(toBuf(msg)).digest());
  const hmacFn = (alg) => (msg, key) => wrapBuf(crypto.createHmac(alg, toBuf(key)).update(toBuf(msg)).digest());
  const CryptoJS = {
    enc,
    MD5: hashFn('md5'),
    SHA1: hashFn('sha1'),
    SHA256: hashFn('sha256'),
    SHA512: hashFn('sha512'),
    HmacMD5: hmacFn('md5'),
    HmacSHA1: hmacFn('sha1'),
    HmacSHA256: hmacFn('sha256'),
    mode: { CBC: 'cbc', ECB: 'ecb', CTR: 'ctr' },
    pad: { Pkcs7: 'pkcs7', NoPadding: 'nopadding' },
    AES: {
      encrypt(msg, key, cfg = {}) {
        const k = toBuf(key);
        const mode = String(cfg.mode || 'cbc').toLowerCase();
        const algo = `aes-${k.length * 8}-${mode}`;
        const iv = mode === 'ecb' ? null : (cfg.iv ? toBuf(cfg.iv) : Buffer.alloc(16));
        const cipher = crypto.createCipheriv(algo, k, iv);
        if (cfg.padding === 'nopadding') cipher.setAutoPadding(false);
        const out = Buffer.concat([cipher.update(toBuf(msg)), cipher.final()]);
        const wa = wrapBuf(out);
        return { ciphertext: wa, toString: (fmt) => fmt ? fmt.stringify(wa) : out.toString('base64') };
      },
      decrypt(cipherParams, key, cfg = {}) {
        const k = toBuf(key);
        const mode = String(cfg.mode || 'cbc').toLowerCase();
        const algo = `aes-${k.length * 8}-${mode}`;
        const iv = mode === 'ecb' ? null : (cfg.iv ? toBuf(cfg.iv) : Buffer.alloc(16));
        const raw = typeof cipherParams === 'string'
          ? Buffer.from(cipherParams, 'base64')
          : toBuf(cipherParams?.ciphertext || cipherParams);
        const decipher = crypto.createDecipheriv(algo, k, iv);
        if (cfg.padding === 'nopadding') decipher.setAutoPadding(false);
        const out = Buffer.concat([decipher.update(raw), decipher.final()]);
        return wrapBuf(out);
      },
    },
  };
  CryptoJS.default = CryptoJS;
  return CryptoJS;
}

function makeDayjsShim() {
  const pad2 = (n) => String(n).padStart(2, '0');
  function wrapDate(d) {
    const dt = d instanceof Date ? d : new Date(d === undefined ? Date.now() : d);
    return {
      format(fmt = 'YYYY-MM-DDTHH:mm:ss') {
        return String(fmt)
          .replace(/YYYY/g, String(dt.getFullYear()))
          .replace(/MM/g, pad2(dt.getMonth() + 1))
          .replace(/DD/g, pad2(dt.getDate()))
          .replace(/HH/g, pad2(dt.getHours()))
          .replace(/mm/g, pad2(dt.getMinutes()))
          .replace(/ss/g, pad2(dt.getSeconds()));
      },
      unix: () => Math.floor(dt.getTime() / 1000),
      valueOf: () => dt.getTime(),
      year: () => dt.getFullYear(),
      month: () => dt.getMonth(),
      date: () => dt.getDate(),
      hour: () => dt.getHours(),
      minute: () => dt.getMinutes(),
      second: () => dt.getSeconds(),
      toISOString: () => dt.toISOString(),
      toDate: () => dt,
    };
  }
  const dayjs = (input) => wrapDate(input);
  dayjs.unix = (sec) => wrapDate(Number(sec) * 1000);
  dayjs.default = dayjs;
  return dayjs;
}

function makeHeShim() {
  const named = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' };
  function decode(str) {
    return String(str ?? '').replace(/&(#x?[0-9a-fA-F]+|[a-zA-Z]+);/g, (m, entity) => {
      if (entity[0] === '#') {
        const code = entity[1] === 'x' || entity[1] === 'X'
          ? parseInt(entity.slice(2), 16)
          : parseInt(entity.slice(1), 10);
        return Number.isFinite(code) ? String.fromCodePoint(code) : m;
      }
      return Object.prototype.hasOwnProperty.call(named, entity) ? named[entity] : m;
    });
  }
  function encode(str) {
    return String(str ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }
  return { decode, encode, unescape: decode, escape: encode, default: { decode, encode, unescape: decode, escape: encode } };
}

function makeQsShim() {
  function stringify(obj) {
    if (!obj || typeof obj !== 'object') return '';
    const sp = new URLSearchParams();
    for (const [k, v] of Object.entries(obj)) {
      if (v === undefined) continue;
      if (Array.isArray(v)) {
        for (const item of v) sp.append(k, String(item ?? ''));
      } else {
        sp.append(k, String(v ?? ''));
      }
    }
    return sp.toString();
  }
  function parse(str) {
    const out = {};
    const sp = new URLSearchParams(String(str ?? '').replace(/^\?/, ''));
    for (const [k, v] of sp.entries()) {
      if (Object.prototype.hasOwnProperty.call(out, k)) {
        out[k] = Array.isArray(out[k]) ? [...out[k], v] : [out[k], v];
      } else {
        out[k] = v;
      }
    }
    return out;
  }
  return { stringify, parse, default: { stringify, parse } };
}

function makeRequireShim(defaultTimeoutMs) {
  const axiosShim = makeAxiosShim(defaultTimeoutMs);
  const cryptoJSShim = makeCryptoJSShim();
  const dayjsShim = makeDayjsShim();
  const heShim = makeHeShim();
  const qsShim = makeQsShim();
  const modules = {
    axios: axiosShim,
    'crypto-js': cryptoJSShim,
    dayjs: dayjsShim,
    he: heShim,
    qs: qsShim,
    querystring: qsShim,
    crypto,
    zlib,
    buffer: { Buffer },
    url: { URL, URLSearchParams },
  };
  return function requireShim(name) {
    const key = String(name || '').replace(/^node:/, '');
    if (Object.prototype.hasOwnProperty.call(modules, key)) {
      return modules[key];
    }
    throw new Error(`Unsupported MusicFree module: ${name}`);
  };
}

async function getOrInitMFPlugin(code, timeoutMs, useCache) {
  const raw = String(code || '');
  const key = 'mf:' + crypto.createHash('sha256').update(raw).digest('hex');
  if (useCache && scriptCache.has(key)) {
    return scriptCache.get(key);
  }
  const moduleObj = { exports: {} };
  const ctx = {
    console: silentConsole,
    setTimeout, clearTimeout, setInterval, clearInterval,
    URL, URLSearchParams, TextEncoder, TextDecoder, Buffer, AbortController, FormData, Headers, Request, Response,
    fetch, atob, btoa,
    module: moduleObj,
    exports: moduleObj.exports,
    require: makeRequireShim(timeoutMs),
    process: { env: {} },
  };
  ctx.globalThis = ctx;
  ctx.global = ctx;
  ctx.window = ctx;
  ctx.self = ctx;
  vm.createContext(ctx);
  new vm.Script(raw, { filename: 'musicfree-plugin.js' }).runInContext(ctx, { timeout: 8000 });
  await new Promise((r) => setImmediate(r));
  const exported = moduleObj.exports && moduleObj.exports.default && typeof moduleObj.exports.default === 'object'
    ? moduleObj.exports.default
    : moduleObj.exports;
  if (!exported || typeof exported !== 'object') {
    throw new Error('MusicFree plugin did not export an object');
  }
  const platform = typeof exported.platform === 'string' ? exported.platform.trim() : '';
  if (!platform || (typeof exported.search !== 'function' && typeof exported.getMediaSource !== 'function')) {
    throw new Error('not a valid MusicFree plugin (missing platform or search/getMediaSource)');
  }
  const entry = { mod: exported, platform };
  if (useCache) {
    putScriptCache(key, entry);
  }
  return entry;
}

async function getOrInitScript(code, timeoutMs, useCache) {
  const raw = String(code || '');
  const hash = crypto.createHash('sha256').update(raw).digest('hex');
  if (useCache && scriptCache.has(hash)) {
    return scriptCache.get(hash);
  }
  let initedData = null;
  let requestHandler = null;
  const lx = {
    version: '2.0.0',
    env: 'desktop',
    currentScriptInfo: { name: '', description: '', version: '', author: '', homepage: '', rawScript: raw },
    EVENT_NAMES,
    on(eventName, handler) {
      if (eventName === EVENT_NAMES.request && typeof handler === 'function') requestHandler = handler;
    },
    send(eventName, data) {
      if (eventName === EVENT_NAMES.inited) initedData = data;
    },
    request: makeRequestImpl(timeoutMs),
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
  vm.createContext(ctx);
  new vm.Script(raw, { filename: 'lx-source.js' }).runInContext(ctx, { timeout: 8000 });
  await new Promise((r) => setImmediate(r));
  const entry = { initedData, requestHandler };
  if (useCache) {
    putScriptCache(hash, entry);
  }
  return entry;
}

async function handleRequest(input, isDaemon) {
  try {
    if (input.mode === 'builtin_search') {
      const list = input.source && input.source !== 'all' ? [input.source] : BUILTIN_SOURCES;
      const out = await Promise.all(list.map(async (s) => {
        try { return await searchBuiltin(s, String(input.query || ''), Number(input.page) || 1, Number(input.limit) || 30); }
        catch (e) { return { source: s, list: [], total: 0, allPage: 0, limit: input.limit || 30, error: (e && e.message) || String(e) }; }
      }));
      return { ok: true, result: out };
    }
    const timeoutMs = Math.min(Math.max(Number(input.timeoutMs) || 12000, 2000), 25000);
    if (input.mode === 'mf_probe' || input.mode === 'mf_search' || input.mode === 'mf_media') {
      const { mod, platform } = await getOrInitMFPlugin(input.code, timeoutMs, isDaemon && input.mode !== 'mf_probe');
      if (input.mode === 'mf_probe') {
        const version = mod.version != null ? String(mod.version) : '';
        const author = mod.author != null ? String(mod.author) : '';
        const supportedSearchType = Array.isArray(mod.supportedSearchType)
          ? mod.supportedSearchType.map((s) => String(s))
          : ['music'];
        return {
          ok: true,
          platform,
          version,
          author,
          supportedSearchType,
          result: { platform, version, author, supportedSearchType },
        };
      }
      if (input.mode === 'mf_search') {
        if (typeof mod.search !== 'function') throw new Error('MusicFree plugin has no search function');
        const res = await mod.search(String(input.query || ''), Number(input.page) || 1, 'music');
        const isEnd = !!(res && res.isEnd);
        const data = Array.isArray(res?.data) ? res.data : (Array.isArray(res) ? res : []);
        return { ok: true, result: { isEnd, data } };
      }
      if (input.mode === 'mf_media') {
        if (typeof mod.getMediaSource !== 'function') throw new Error('MusicFree plugin has no getMediaSource function');
        const res = await mod.getMediaSource(input.musicItem, String(input.quality || 'standard'));
        return { ok: true, result: res === undefined ? null : res };
      }
    }
    const { initedData, requestHandler } = await getOrInitScript(input.code, timeoutMs, isDaemon && input.mode === 'request');
    if (input.mode === 'probe') {
      if (!initedData || !initedData.sources) throw new Error('script did not send inited event');
      return { ok: true, sources: initedData.sources, openDevTools: !!initedData.openDevTools };
    }
    if (input.mode === 'request') {
      if (!requestHandler) throw new Error('script has no request handler');
      const result = await requestHandler({ source: input.source, action: input.action, info: input.info });
      return { ok: true, result: result === undefined ? null : result };
    }
    throw new Error('unknown mode: ' + input.mode);
  } catch (e) {
    return { ok: false, error: (e && e.message) || String(e) };
  }
}

async function emit(obj) {
  const line = '__LX_RESULT__' + JSON.stringify(obj) + '\n';
  await new Promise((resolve) => process.stdout.write(line, resolve));
}

if (process.argv.includes('--daemon')) {
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  for await (const line of rl) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    let input;
    try {
      input = JSON.parse(trimmed);
    } catch (e) {
      await emit({ ok: false, error: 'invalid json: ' + ((e && e.message) || String(e)) });
      continue;
    }
    const res = await handleRequest(input, true);
    await emit(res);
  }
  process.exit(0);
} else {
  const input = JSON.parse(await new Promise((resolve) => {
    let data = '';
    process.stdin.setEncoding('utf8');
    process.stdin.on('data', (c) => { data += c; });
    process.stdin.on('end', () => resolve(data || '{}'));
  }));
  const res = await handleRequest(input, false);
  await emit(res);
  process.exit(0);
}
