/**
 * Lyrics parsing, bilingual pairing, word-level karaoke parsing,
 * instrumental interlude detection, and playback sync utilities.
 */

const WORD_TAG_RE = /<(\d{1,3}):(\d{2})(?:[.:](\d{1,3}))?>/g;
const LRC_META_RE = /^\[(ti|ar|al|by|offset|re|ve):.*\]$/i;

function parseTimestampMs(minStr, secStr, fracStr = '') {
  const m = parseInt(minStr, 10) || 0;
  const s = parseInt(secStr, 10) || 0;
  let ms = 0;
  if (fracStr) {
    if (fracStr.length === 1) ms = parseInt(fracStr, 10) * 100;
    else if (fracStr.length === 2) ms = parseInt(fracStr, 10) * 10;
    else ms = parseInt(fracStr.slice(0, 3), 10);
  }
  return (m * 60 + s) * 1000 + ms;
}

/**
 * Extracts enhanced LRC word-level timestamps (<mm:ss.xx>word) if present.
 */
function parseEnhancedWords(rawText, lineStartMs) {
  const str = String(rawText || '');
  if (!str.includes('<')) return { text: str.trim(), words: null };
  WORD_TAG_RE.lastIndex = 0;
  const matches = [];
  let m;
  while ((m = WORD_TAG_RE.exec(str)) !== null) {
    matches.push({
      index: m.index,
      len: m[0].length,
      timeMs: parseTimestampMs(m[1], m[2], m[3] || ''),
    });
  }
  if (!matches.length) return { text: str.trim(), words: null };

  const words = [];
  if (matches[0].index > 0) {
    const prefix = str.slice(0, matches[0].index);
    if (prefix.trim()) {
      words.push({ timeMs: lineStartMs, endMs: matches[0].timeMs, text: prefix });
    }
  }
  for (let i = 0; i < matches.length; i++) {
    const cur = matches[i];
    const nextStart = i + 1 < matches.length ? matches[i + 1].index : str.length;
    const chunk = str.slice(cur.index + cur.len, nextStart);
    if (chunk) {
      words.push({
        timeMs: cur.timeMs,
        endMs: i + 1 < matches.length ? matches[i + 1].timeMs : cur.timeMs + 450,
        text: chunk,
      });
    }
  }
  const plainText = words.map((w) => w.text).join('').trim();
  return { text: plainText, words: words.length ? words : null };
}

/**
 * Builds a structured display model from backend synced lyric lines:
 * - Merges duplicate-timestamp lines (<= 50ms) into primary + translation pairs
 * - Parses enhanced word-level timestamps when present
 * - Inserts instrumental interlude indicators for long intros (>= 3.5s) and gaps (>= 5.5s)
 */
export function buildLyricsModel(rawLines = [], durationSec = 0) {
  if (!Array.isArray(rawLines) || !rawLines.length) {
    return { entries: [], hasTranslations: false, hasKaraoke: false };
  }

  const normalized = rawLines
    .map((ln) => ({
      timeMs: Math.max(0, Number(ln?.timeMs) || 0),
      rawText: String(ln?.text || '').trim(),
    }))
    .filter((ln) => !LRC_META_RE.test(ln.rawText))
    .sort((a, b) => a.timeMs - b.timeMs);

  const merged = [];
  let hasTranslations = false;
  let hasKaraoke = false;

  for (const item of normalized) {
    const parsed = parseEnhancedWords(item.rawText, item.timeMs);
    const text = parsed.text;
    const prev = merged[merged.length - 1];

    // Pair translation when timestamp matches previous non-empty line within 50ms
    if (prev && text && prev.text && Math.abs(item.timeMs - prev.timeMs) <= 50) {
      if (text !== prev.text) {
        prev.translation = prev.translation ? `${prev.translation} · ${text}` : text;
        hasTranslations = true;
      }
      continue;
    }

    // Drop consecutive blank lines
    if (!text && prev && !prev.text) continue;

    if (parsed.words) hasKaraoke = true;
    merged.push({
      kind: 'line',
      timeMs: item.timeMs,
      endMs: item.timeMs + 4000,
      text,
      translation: '',
      words: parsed.words,
    });
  }

  // Strip trailing empty lines
  while (merged.length && !merged[merged.length - 1].text) {
    merged.pop();
  }
  if (!merged.length) {
    return { entries: [], hasTranslations: false, hasKaraoke: false };
  }

  const totalMs = Number.isFinite(durationSec) && durationSec > 0 ? Math.round(durationSec * 1000) : 0;

  // Compute endMs for every merged entry
  for (let i = 0; i < merged.length; i++) {
    const cur = merged[i];
    const next = merged[i + 1];
    if (next) {
      cur.endMs = Math.max(cur.timeMs + 400, next.timeMs);
    } else if (totalMs > cur.timeMs + 600) {
      cur.endMs = Math.min(totalMs, cur.timeMs + 8000);
    } else {
      cur.endMs = cur.timeMs + 5000;
    }
    if (cur.words && cur.words.length) {
      const lastW = cur.words[cur.words.length - 1];
      if (lastW.endMs < cur.endMs && cur.endMs - lastW.timeMs <= 4000) {
        lastW.endMs = cur.endMs;
      }
    }
  }

  // Build final display list with intro & instrumental interlude dots
  const entries = [];
  if (merged[0].timeMs >= 3500) {
    entries.push({
      kind: 'interlude',
      timeMs: 0,
      endMs: merged[0].timeMs,
      text: '',
      translation: '',
      words: null,
    });
  }

  for (let i = 0; i < merged.length; i++) {
    const cur = merged[i];
    if (!cur.text) {
      // Explicit blank timestamp line in LRC marks an instrumental break
      const next = merged[i + 1];
      if (next && next.timeMs - cur.timeMs >= 2500) {
        entries.push({
          kind: 'interlude',
          timeMs: cur.timeMs,
          endMs: next.timeMs,
          text: '',
          translation: '',
          words: null,
        });
      }
      continue;
    }

    const next = merged[i + 1];
    const gap = next ? next.timeMs - cur.timeMs : 0;
    // If there is a very long instrumental gap (>= 9.5s) after a lyric line, cap the vocal line and add an interlude indicator
    if (next && next.text && gap >= 9500) {
      const vocalDur = Math.min(Math.max(2800, cur.text.length * 220), 5200);
      const interludeStart = cur.timeMs + vocalDur;
      if (next.timeMs - interludeStart >= 3500) {
        entries.push({ ...cur, endMs: interludeStart });
        entries.push({
          kind: 'interlude',
          timeMs: interludeStart,
          endMs: next.timeMs,
          text: '',
          translation: '',
          words: null,
        });
        continue;
      }
    }
    entries.push(cur);
  }

  return { entries, hasTranslations, hasKaraoke };
}

/**
 * Splits unsynced plain-text lyrics into clean stanzas.
 */
export function parsePlainLyrics(raw) {
  const text = String(raw || '').replace(/\r\n?/g, '\n').trim();
  if (!text) return [];
  return text
    .split(/\n{2,}/)
    .map((block) =>
      block
        .split('\n')
        .map((l) => l.trim())
        .filter((l) => l && !LRC_META_RE.test(l))
    )
    .filter((stanza) => stanza.length > 0);
}

/**
 * Finds the active lyric entry index for the given playback position in milliseconds.
 */
export function findActiveLyricIndex(lines, currentMs) {
  if (!lines || !lines.length) return -1;
  let lo = 0;
  let hi = lines.length - 1;
  let ans = -1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (lines[mid].timeMs <= currentMs) {
      ans = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }
  return ans;
}

/**
 * Computes normalized progress [0..1] within an active lyric entry or interlude.
 */
export function computeEntryProgress(entry, currentMs) {
  if (!entry) return 0;
  const span = Math.max(200, (entry.endMs || entry.timeMs + 4000) - entry.timeMs);
  return Math.max(0, Math.min(1, (currentMs - entry.timeMs) / span));
}

export function formatTime(seconds) {
  if (!Number.isFinite(seconds) || seconds < 0) return '0:00';
  const total = Math.floor(seconds);
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${s < 10 ? '0' : ''}${s}`;
}
