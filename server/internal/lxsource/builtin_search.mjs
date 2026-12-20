// Built-in search sources ported from lx-music-desktop's musicSdk (MIT).
// LX Music searches its built-in providers (kw/kg/tx/wy/mg) and only uses the
// custom source for musicUrl; this module mirrors that behavior for Auralis.
import crypto from 'node:crypto';

const UA = 'Mozilla/5.0 (Windows NT 10.0; WOW64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/69.0.3497.100 Safari/537.36';
const numFix = (n) => (n < 10 ? '0' + n : '' + n);
const formatPlayTime = (time) => { const m = Math.trunc(time / 60); const s = Math.trunc(time % 60); return m === 0 && s === 0 ? '--/--' : numFix(m) + ':' + numFix(s); };
const sizeFormate = (size) => { if (!size) return '0 B'; const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']; const number = Math.floor(Math.log(size) / Math.log(1024)); return `${(size / Math.pow(1024, Math.floor(number))).toFixed(2)} ${units[number]}`; };
const decodeName = (str) => {
  if (!str) return '';
  return String(str).replace(/&(#x?[0-9a-f]+|[a-z]+);/gi, (m, e) => {
    if (e[0] === '#') { const n = e[1].toLowerCase() === 'x' ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10); return Number.isFinite(n) ? String.fromCodePoint(n) : m; }
    return ({ amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' }[e.toLowerCase()] ?? m);
  });
};
const formatSingerName = (singers, nameKey = 'name', join = '、') => {
  if (Array.isArray(singers)) return decodeName(singers.map((x) => (x && x[nameKey]) || '').filter(Boolean).join(join));
  return decodeName(String(singers ?? ''));
};
async function fetchJson(url, opts = {}) {
  const res = await fetch(url, { ...opts, headers: { 'User-Agent': UA, ...(opts.headers || {}) }, signal: AbortSignal.timeout(opts.timeout || 25000) });
  const text = await res.text();
  let body; try { body = JSON.parse(text); } catch { body = text; }
  return { statusCode: res.status, body, text };
}

function toNewMusicInfo(old) {
  const meta = { songId: old.songmid, albumName: old.albumName || '', picUrl: old.img || old.pic || null };
  const newInfo = { id: `${old.source}_${old.songmid}`, name: old.name, singer: old.singer, source: old.source, interval: old.interval, meta };
  meta.qualitys = old.types || []; meta._qualitys = old._types || {}; meta.albumId = old.albumId;
  if (old.source === 'kg') { meta.hash = old.hash; meta.albumAudioId = old.albumAudioId; newInfo.id = old.songmid + '_' + old.hash; }
  else if (old.source === 'tx') { meta.strMediaMid = old.strMediaMid; meta.id = old.songId; meta.albumMid = old.albumMid; }
  else if (old.source === 'mg') { meta.copyrightId = old.copyrightId; meta.lrcUrl = old.lrcUrl; meta.mrcUrl = old.mrcUrl; meta.trcUrl = old.trcUrl; }
  // LX's new MusicInfo shape plus old compatibility fields (some LX sources read old names)
  return { ...old, ...newInfo };
}

// ---------------------------------------------------------------------------
// kw — port of src/renderer/utils/musicSdk/kw/musicSearch.js
async function searchKw(str, page, limit) {
  const url = `http://search.kuwo.cn/r.s?client=kt&all=${encodeURIComponent(str)}&pn=${page - 1}&rn=${limit}&uid=794762570&ver=kwplayer_ar_9.2.2.1&vipver=1&show_copyright_off=1&newver=1&ft=music&cluster=0&strategy=2012&encoding=utf8&rformat=json&vermerge=1&mobi=1&issubtitle=1`;
  let last; for (let attempt = 0; attempt < 3; attempt++) {
    try {
      const { body } = await fetchJson(url);
      last = body;
      if (!body || (body.TOTAL !== '0' && body.SHOW === '0')) continue;
      const list = []; const seen = new Set(); for (const info of (body.abslist || [])) {
        if (!info.N_MINFO) return null;
        const songId = String(info.MUSICRID || '').replace('MUSIC_', ''); if (!songId || seen.has(songId)) continue; seen.add(songId);
        const types = []; const _types = {};
        for (const it of String(info.N_MINFO).split(';')) { const m = it.match(/level:(\w+),bitrate:(\d+),format:(\w+),size:([\w.]+)/); if (!m) continue; const map = { '4000': 'flac24bit', '2000': 'flac', '320': '320k', '128': '128k' }; const ty = map[m[2]]; if (ty) { types.push({ type: ty, size: m[4] }); _types[ty] = { size: m[4].toUpperCase() }; } }
        types.reverse();
        const interval = parseInt(info.DURATION, 10);
        list.push({ name: decodeName(info.SONGNAME), singer: formatSingerName(decodeName(info.ARTIST)), source: 'kw', songmid: songId, albumId: decodeName(info.ALBUMID || ''), interval: Number.isNaN(interval) ? 0 : formatPlayTime(interval), albumName: info.ALBUM ? decodeName(info.ALBUM) : '', lrc: null, img: null, otherSource: null, types, _types, typeUrl: {} });
      }
      const total = parseInt(body.TOTAL, 10) || list.length;
      return { source: 'kw', list: list.map(toNewMusicInfo), total, allPage: Math.ceil(total / limit), limit };
    } catch (e) { last = e; }
  }
  throw new Error('kw search failed: ' + (last && last.message ? last.message : 'no result'));
}

// ---------------------------------------------------------------------------
// kg — port of src/renderer/utils/musicSdk/kg/musicSearch.js
function kgFilter(rawData) {
  const types = []; const _types = {};
  if (rawData.FileSize !== 0) { const size = sizeFormate(rawData.FileSize); types.push({ type: '128k', size, hash: rawData.FileHash }); _types['128k'] = { size, hash: rawData.FileHash }; }
  if (rawData.HQFileSize !== 0) { const size = sizeFormate(rawData.HQFileSize); types.push({ type: '320k', size, hash: rawData.HQFileHash }); _types['320k'] = { size, hash: rawData.HQFileHash }; }
  if (rawData.SQFileSize !== 0) { const size = sizeFormate(rawData.SQFileSize); types.push({ type: 'flac', size, hash: rawData.SQFileHash }); _types.flac = { size, hash: rawData.SQFileHash }; }
  if (rawData.ResFileSize !== 0) { const size = sizeFormate(rawData.ResFileSize); types.push({ type: 'flac24bit', size, hash: rawData.ResFileHash }); _types.flac24bit = { size, hash: rawData.ResFileHash }; }
  return { singer: decodeName(formatSingerName(rawData.Singers, 'name')), name: decodeName(`${rawData.OriSongName}${rawData.Suffix ? ` ${rawData.Suffix}` : ''}`), albumName: decodeName(rawData.AlbumName), albumId: rawData.AlbumID, songmid: rawData.Audioid, albumAudioId: rawData.MixSongID, source: 'kg', interval: formatPlayTime(rawData.Duration), _interval: rawData.Duration, img: null, lrc: null, otherSource: null, hash: rawData.FileHash, types, _types, typeUrl: {} };
}
async function searchKg(str, page, limit) {
  const url = `http://songsearch.kugou.com/song_search_v2?platform=AndroidFilter&iscorrection=1&keyword=${encodeURIComponent(str)}&hifiquality=0&pagesize=${limit}&PrivilegeFilter=0&page=${page}`;
  const { body } = await fetchJson(url);
  if (!body || body.error_code !== 0) throw new Error('kg search failed: ' + (body && body.error_msg || 'bad response'));
  const ids = new Set(); const list = [];
  for (const item of (body.data?.lists || [])) {
    const key = item.Audioid + item.FileHash; if (ids.has(key)) continue; ids.add(key); list.push(kgFilter(item));
    for (const childItem of (item.Grp || [])) { const k2 = childItem.Audioid + childItem.FileHash; if (ids.has(k2)) continue; ids.add(k2); list.push(kgFilter(childItem)); }
  }
  const total = body.data?.total || list.length;
  return { source: 'kg', list: list.map(toNewMusicInfo), total, allPage: Math.ceil(total / limit), limit };
}

// ---------------------------------------------------------------------------
// tx — port of src/renderer/utils/musicSdk/tx/{musicSearch.js,utils/*}
function zzcSign(text) {
  const PART_1_INDEXES = [23, 14, 6, 36, 16, 40, 7, 19]; const PART_2_INDEXES = [16, 1, 32, 12, 19, 27, 8, 5];
  const SCRAMBLE_VALUES = [89, 39, 179, 150, 218, 82, 58, 252, 177, 52, 186, 123, 120, 64, 242, 133, 143, 161, 121, 179];
  const hash = crypto.createHash('sha1').update(text).digest('hex');
  const p1 = PART_1_INDEXES.map((i) => hash[i]).join(''); const p2 = PART_2_INDEXES.map((i) => hash[i]).join('');
  const p3 = SCRAMBLE_VALUES.map((v, i) => v ^ parseInt(hash.slice(i * 2, i * 2 + 2), 16));
  const b64 = Buffer.from(p3).toString('base64').replace(/[\\/+=]/g, '');
  return `zzc${p1}${b64}${p2}`.toLowerCase();
}
function getSearchId() { let guid = ''; for (let i = 0; i < 32; i++) guid += Math.floor(Math.random() * 16).toString(16); return guid.toUpperCase() + String(Math.floor(Math.random() * 100000)).padStart(5, '0'); }
async function txRequest(data) { const sign = zzcSign(JSON.stringify(data)); return fetchJson('https://u.y.qq.com/cgi-bin/musics.fcg?sign=' + sign, { method: 'POST', headers: { 'User-Agent': 'QQMusic 14090508(android 12)', 'Content-Type': 'application/json' }, body: JSON.stringify(data) }); }
function txHandle(rawList) {
  if (!Array.isArray(rawList)) return [];
  const list = [];
  for (const item of rawList) { if (!item.file?.media_mid) continue; const file = item.file; const types = []; const _types = {};
    if (file.size_128mp3 !== 0) { const size = sizeFormate(file.size_128mp3); types.push({ type: '128k', size }); _types['128k'] = { size }; }
    if (file.size_320mp3 !== 0) { const size = sizeFormate(file.size_320mp3); types.push({ type: '320k', size }); _types['320k'] = { size }; }
    if (file.size_flac !== 0) { const size = sizeFormate(file.size_flac); types.push({ type: 'flac', size }); _types.flac = { size }; }
    if (file.size_hires !== 0) { const size = sizeFormate(file.size_hires); types.push({ type: 'flac24bit', size }); _types.flac24bit = { size }; }
    let albumId = '', albumName = ''; if (item.album) { albumName = item.album.name || ''; albumId = item.album.mid || ''; }
    list.push({ singer: formatSingerName(item.singer, 'name'), name: item.title || item.name || '', albumName, albumId, source: 'tx', interval: item.interval ? formatPlayTime(item.interval) : null, songId: item.id, albumMid: item.album?.mid ?? '', strMediaMid: item.file.media_mid, songmid: item.mid, img: (albumId === '' || albumId === '空') ? (item.singer?.length ? `https://y.gtimg.cn/music/photo_new/T001R500x500M000${item.singer[0].mid}.jpg` : '') : `https://y.gtimg.cn/music/photo_new/T002R500x500M000${albumId}.jpg`, types, _types, typeUrl: {} });
  }
  return list;
}
async function searchTx(str, page, limit) {
  let last;
  for (let attempt = 0; attempt < 4; attempt++) {
    try {
      const payload = { comm: { _channelid: '0', _os_version: '6.2.9200-2', ct: '19', cv: '2151', guid: '1F70E520B2EAA7D25E11760783C53CA9', patch: '118', psrf_access_token_expiresAt: 0, psrf_qqaccess_token: '', psrf_qqopenid: '', psrf_qqunionid: '', tmeAppID: 'qqmusic', tmeLoginType: 0, uin: '0', wid: '7223299733393904640' }, 'music.search.SearchCgiService': { module: 'music.search.SearchCgiService', method: 'DoSearchForQQMusicDesktop', param: { grp: 1, num_per_page: limit, page_num: page, query: str, remoteplace: 'txt.newclient.top', search_type: 0, searchid: getSearchId() } } };
      const { body } = await txRequest(payload); last = body;
      const req = body?.['music.search.SearchCgiService'] ?? body?.req;
      if (!req || body.code != 0 || req.code != 0) continue;
      const data = req.data; const list = txHandle(data?.body?.song?.list || []);
      const total = data?.meta?.sum || list.length;
      return { source: 'tx', list: list.map(toNewMusicInfo), total, allPage: Math.ceil(total / limit), limit };
    } catch (e) { last = e; }
  }
  throw new Error('tx search failed: ' + (last && last.message ? last.message : 'bad response'));
}

// ---------------------------------------------------------------------------
// wy — port of src/renderer/utils/musicSdk/wy/{musicSearch.js,utils/*}
const WY_IV = Buffer.from('0102030405060708'); const WY_PRESET = Buffer.from('0CoJUm6Qyw8W8jud'); const WY_EAPI_KEY = 'e82ckenh8dichen8';
function aesEncrypt(buf, mode, key, iv) { const c = crypto.createCipheriv(mode, key, iv || null); return Buffer.concat([c.update(buf), c.final()]); }
function eapiParams(url, object) { const text = JSON.stringify(object); const message = `nobody${url}use${text}md5forencrypt`; const digest = crypto.createHash('md5').update(message).digest('hex'); const data = `${url}-36cd479b6b5-${text}-36cd479b6b5-${digest}`; return { params: aesEncrypt(Buffer.from(data), 'aes-128-ecb', WY_EAPI_KEY, null).toString('hex').toUpperCase() }; }
async function wyEapiRequest(url, data) {
  const form = eapiParams(url, data);
  return fetchJson('http://interface.music.163.com/eapi/batch', { method: 'POST', headers: { 'User-Agent': 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/60.0.3112.90 Safari/537.36', origin: 'https://music.163.com', 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams(form).toString() });
}
function wyHandleCloud(rawList) {
  if (!rawList) return [];
  return rawList.map((item) => {
    const types = []; const _types = {}; let size;
    if (item.privilege?.maxBrLevel === 'hires') { size = item.hr ? sizeFormate(item.hr.size) : null; types.push({ type: 'flac24bit', size }); _types.flac24bit = { size }; }
    switch (item.privilege?.maxbr) {
      case 999000: size = item.sq ? sizeFormate(item.sq.size) : null; types.push({ type: 'flac', size }); _types.flac = { size };
      case 320000: size = item.h ? sizeFormate(item.h.size) : null; types.push({ type: '320k', size }); _types['320k'] = { size };
      case 192000: case 128000: size = item.l ? sizeFormate(item.l.size) : null; types.push({ type: '128k', size }); _types['128k'] = { size };
    }
    types.reverse();
    return { singer: wySinger(item.ar), name: item.name, albumName: item.al?.name || '', albumId: item.al?.id, source: 'wy', interval: formatPlayTime(item.dt / 1000), songmid: item.id, img: item.al?.picUrl || null, lrc: null, types, _types, typeUrl: {} };
  });
}
function wySinger(ar) { return (ar || []).map((s) => s.name).join('、'); }
async function searchWy(str, page, limit) {
  let last;
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      // LX's current /api/search/song/list/page now returns code 400 for anonymous search;
      // use LX's earlier cloudsearch eapi payload, which still works for the same data shape.
      const res = await wyEapiRequest('/api/cloudsearch/pc', { s: str, type: 1, limit, total: page == 1, offset: limit * (page - 1) });
      const body = res.body; last = body;
      if (!body || body.code !== 200 || !body.result) continue;
      const list = wyHandleCloud(body.result.songs || []);
      const total = body.result.songCount || list.length;
      return { source: 'wy', list: list.map(toNewMusicInfo), total, allPage: Math.ceil(total / limit), limit };
    } catch (e) { last = e; }
  }
  throw new Error('wy search failed: ' + (last && last.message ? last.message : 'bad response'));
}

// ---------------------------------------------------------------------------
// mg — port of src/renderer/utils/musicSdk/mg/musicSearch.js
const mgMd5 = (s) => crypto.createHash('md5').update(s).digest('hex');
function mgSignature(time, str) { const deviceId = '963B7AA0D21511ED807EE5846EC87D20'; const signatureMd5 = '6cdc72a439cef99a3418d2a78aa28c73'; const sign = mgMd5(`${str}${signatureMd5}yyapp2d16148780a1dcc7408e06336b98cfd50${deviceId}${time}`); return { sign, deviceId }; }
function mgFilter(rawData) {
  const list = []; const ids = new Set();
  for (const item of rawData) for (const data of item) { if (!data.songId || !data.copyrightId || ids.has(data.copyrightId)) continue; ids.add(data.copyrightId); const types = []; const _types = {};
    for (const type of data.audioFormats || []) { let size; switch (type.formatType) { case 'PQ': size = sizeFormate(type.asize ?? type.isize); types.push({ type: '128k', size }); _types['128k'] = { size }; break; case 'HQ': size = sizeFormate(type.asize ?? type.isize); types.push({ type: '320k', size }); _types['320k'] = { size }; break; case 'SQ': size = sizeFormate(type.asize ?? type.isize); types.push({ type: 'flac', size }); _types.flac = { size }; break; case 'ZQ24': size = sizeFormate(type.asize ?? type.isize); types.push({ type: 'flac24bit', size }); _types.flac24bit = { size }; break; } }
    let img = data.img3 || data.img2 || data.img1 || null; if (img && !/https?:/.test(data.img3 || '')) img = 'http://d.musicapp.migu.cn' + img;
    list.push({ singer: formatSingerName(data.singerList), name: data.name, albumName: data.album, albumId: data.albumId, songmid: data.songId, copyrightId: data.copyrightId, source: 'mg', interval: formatPlayTime(data.duration), img, lrc: null, lrcUrl: data.lrcUrl, mrcUrl: data.mrcurl, trcUrl: data.trcUrl, types, _types, typeUrl: {} });
  }
  return list;
}
async function searchMg(str, page, limit) {
  const time = Date.now().toString(); const signData = mgSignature(time, str);
  const url = `https://jadeite.migu.cn/music_search/v3/search/searchAll?isCorrect=0&isCopyright=1&searchSwitch=%7B%22song%22%3A1%2C%22album%22%3A0%2C%22singer%22%3A0%2C%22tagSong%22%3A1%2C%22mvSong%22%3A0%2C%22bestShow%22%3A1%2C%22songlist%22%3A0%2C%22lyricSong%22%3A0%7D&pageSize=${limit}&text=${encodeURIComponent(str)}&pageNo=${page}&sort=0&sid=USS`;
  const { body } = await fetchJson(url, { headers: { uiVersion: 'A_music_3.6.1', deviceId: signData.deviceId, timestamp: time, sign: signData.sign, channel: '0146921', 'User-Agent': 'Mozilla/5.0 (Linux; U; Android 11.0.0; zh-cn; MI 11 Build/OPR1.170623.032) AppleWebKit/534.30 (KHTML, like Gecko) Version/4.0 Mobile Safari/534.30' } });
  if (!body || body.code !== '000000') throw new Error('mg search failed: ' + (body ? body.info : 'bad response'));
  const srd = body.songResultData || { resultList: [], totalCount: 0 };
  const list = mgFilter(srd.resultList || []); const total = parseInt(srd.totalCount, 10) || list.length;
  return { source: 'mg', list: list.map(toNewMusicInfo), total, allPage: Math.ceil(total / limit), limit };
}

export async function searchBuiltin(source, str, page = 1, limit = 30) {
  if (source === 'kw') return searchKw(str, page, limit);
  if (source === 'kg') return searchKg(str, page, limit);
  if (source === 'tx') return searchTx(str, page, limit);
  if (source === 'wy') return searchWy(str, page, limit);
  if (source === 'mg') return searchMg(str, page, limit);
  throw new Error('unknown builtin source: ' + source);
}

export const BUILTIN_SOURCES = ['kw', 'kg', 'tx', 'wy', 'mg'];
