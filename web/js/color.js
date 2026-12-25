/**
 * Poster-level client-side cover palette extractor for dynamic ambient gradients & surface tinting.
 * Samples an image on an offscreen 24x24 canvas using Hue-bucket quantization (18 buckets) so
 * complementary dual-color covers never average into muddy brown, detects B&W monochrome photography,
 * and proxies cross-origin external cover URLs through /api/cover/proxy to avoid canvas CORS taint.
 */

const PALETTE_CACHE_MAX = 120;
const SAMPLE_SIZE = 24;
const HUE_BUCKETS = 18; // 20deg per bucket
const SECONDARY_MIN_HUE_DIST = 35; // degrees
const MONOCHROME_SAT_THRESHOLD = 0.14;
const MONOCHROME_RATIO_THRESHOLD = 0.85;

const paletteCache = new Map();
const inFlightPalettes = new Map();

function clamp(v, min, max) {
  return Math.max(min, Math.min(max, v));
}

function clampByte(v) {
  return Math.round(clamp(Number(v) || 0, 0, 255));
}

function rgbToHsl(r, g, b) {
  const rn = r / 255;
  const gn = g / 255;
  const bn = b / 255;
  const max = Math.max(rn, gn, bn);
  const min = Math.min(rn, gn, bn);
  const d = max - min;
  const l = (max + min) / 2;

  if (d === 0) {
    return [0, 0, l];
  }

  const s = l > 0.5 ? d / (2 - max - min) : d / (max + min);
  let h;
  if (max === rn) {
    h = ((gn - bn) / d + (gn < bn ? 6 : 0)) * 60;
  } else if (max === gn) {
    h = ((bn - rn) / d + 2) * 60;
  } else {
    h = ((rn - gn) / d + 4) * 60;
  }
  return [h % 360, s, l];
}

function hslToRgb(h, s, l) {
  const hn = ((h % 360) + 360) % 360;
  const sn = clamp(s, 0, 1);
  const ln = clamp(l, 0, 1);
  const c = (1 - Math.abs(2 * ln - 1)) * sn;
  const x = c * (1 - Math.abs(((hn / 60) % 2) - 1));
  const m = ln - c / 2;

  let r = 0;
  let g = 0;
  let b = 0;
  if (hn < 60) {
    r = c; g = x; b = 0;
  } else if (hn < 120) {
    r = x; g = c; b = 0;
  } else if (hn < 180) {
    r = 0; g = c; b = x;
  } else if (hn < 240) {
    r = 0; g = x; b = c;
  } else if (hn < 300) {
    r = x; g = 0; b = c;
  } else {
    r = c; g = 0; b = x;
  }
  return [
    clampByte((r + m) * 255),
    clampByte((g + m) * 255),
    clampByte((b + m) * 255),
  ];
}

function hueDistance(h1, h2) {
  const diff = Math.abs((((h1 - h2) % 360) + 360) % 360);
  return diff > 180 ? 360 - diff : diff;
}

function shiftRgbHue(rgb, deg = 28, satMul = 0.92, lumMul = 0.96) {
  const [h, s, l] = rgbToHsl(rgb[0], rgb[1], rgb[2]);
  return hslToRgb(
    (h + deg) % 360,
    clamp(s * satMul, 0.22, 0.9),
    clamp(l * lumMul, 0.28, 0.68)
  );
}

function normalizeVibrantRgb(rgb) {
  const [h, s, l] = rgbToHsl(rgb[0], rgb[1], rgb[2]);
  const targetS = clamp(s, 0.3, 0.92);
  const targetL = clamp(l, 0.32, 0.68);
  return hslToRgb(h, targetS, targetL);
}

function makeMutedTint(rgb) {
  const [h, s, l] = rgbToHsl(rgb[0], rgb[1], rgb[2]);
  return hslToRgb(h, clamp(s * 0.72, 0.08, 0.42), clamp(l, 0.24, 0.52));
}

function clonePalette(p) {
  return {
    primary: [...p.primary],
    secondary: [...p.secondary],
    tint: [...p.tint],
    isMonochrome: Boolean(p.isMonochrome),
    isFallback: Boolean(p.isFallback),
  };
}

function fallbackPalette() {
  const base = defaultAccentRGB();
  return {
    primary: [...base],
    secondary: shiftRgbHue(base, 28),
    tint: makeMutedTint(base),
    isMonochrome: false,
    isFallback: true,
  };
}

function resolveCanvasSafeCoverUrl(url) {
  const raw = String(url || '').trim();
  if (!raw) return '';
  if (/^https?:\/\//i.test(raw)) {
    try {
      const parsed = new URL(raw);
      if (typeof window !== 'undefined' && window.location && parsed.origin === window.location.origin) {
        return raw;
      }
      return `/api/cover/proxy?url=${encodeURIComponent(raw)}`;
    } catch {
      return raw;
    }
  }
  return raw;
}

function lruGet(key) {
  if (!paletteCache.has(key)) return null;
  const val = paletteCache.get(key);
  paletteCache.delete(key);
  paletteCache.set(key, val);
  return clonePalette(val);
}

function lruSet(key, val) {
  if (paletteCache.has(key)) {
    paletteCache.delete(key);
  }
  while (paletteCache.size >= PALETTE_CACHE_MAX) {
    const oldestKey = paletteCache.keys().next().value;
    if (oldestKey === undefined) break;
    paletteCache.delete(oldestKey);
  }
  paletteCache.set(key, clonePalette(val));
}

function extractPaletteFromImageData(data) {
  const vibrantBuckets = Array.from({ length: HUE_BUCKETS }, () => ({
    weight: 0,
    r: 0,
    g: 0,
    b: 0,
    satSum: 0,
    count: 0,
  }));
  const areaBuckets = Array.from({ length: HUE_BUCKETS }, () => ({
    weight: 0,
    r: 0,
    g: 0,
    b: 0,
  }));

  let totalOpaque = 0;
  let totalLowSat = 0;
  let nonExtremeCount = 0;
  let lowSatNonExtreme = 0;

  let neutralWeight = 0;
  let neutralR = 0;
  let neutralG = 0;
  let neutralB = 0;

  let allWeight = 0;
  let allR = 0;
  let allG = 0;
  let allB = 0;

  for (let i = 0; i < data.length; i += 4) {
    const r = data[i];
    const g = data[i + 1];
    const b = data[i + 2];
    const a = data[i + 3];
    if (a < 128) continue;

    totalOpaque += 1;
    const [h, s, l] = rgbToHsl(r, g, b);
    if (s < MONOCHROME_SAT_THRESHOLD) {
      totalLowSat += 1;
    }

    const gentleW = 0.35 + (1 - Math.abs(l - 0.5) * 1.3);
    const clampedAllW = clamp(gentleW, 0.15, 1.0);
    allWeight += clampedAllW;
    allR += r * clampedAllW;
    allG += g * clampedAllW;
    allB += b * clampedAllW;

    if (l < 0.06 || l > 0.94) continue;

    nonExtremeCount += 1;
    const midL = clamp(1 - Math.abs(l - 0.52) * 1.45, 0.12, 1.0);
    const areaW = 0.45 + midL * 0.55;

    if (s < MONOCHROME_SAT_THRESHOLD) {
      lowSatNonExtreme += 1;
      neutralWeight += areaW;
      neutralR += r * areaW;
      neutralG += g * areaW;
      neutralB += b * areaW;
      continue;
    }

    const bucketIdx = Math.floor((((h % 360) + 360) % 360) / (360 / HUE_BUCKETS)) % HUE_BUCKETS;
    const ab = areaBuckets[bucketIdx];
    ab.weight += areaW;
    ab.r += r * areaW;
    ab.g += g * areaW;
    ab.b += b * areaW;

    if (l >= 0.08 && l <= 0.92) {
      const vibW = (0.28 + Math.pow(s, 1.35) * 2.4) * midL;
      const vb = vibrantBuckets[bucketIdx];
      vb.weight += vibW;
      vb.r += r * vibW;
      vb.g += g * vibW;
      vb.b += b * vibW;
      vb.satSum += s * vibW;
      vb.count += 1;
    }
  }

  if (totalOpaque === 0) {
    return fallbackPalette();
  }

  const isMonoByNonExtreme =
    nonExtremeCount >= 12 && lowSatNonExtreme / nonExtremeCount >= MONOCHROME_RATIO_THRESHOLD;
  const isMonoByAll =
    nonExtremeCount < 12 && totalLowSat / totalOpaque >= MONOCHROME_RATIO_THRESHOLD;

  // Build scored vibrant clusters
  const scored = [];
  for (let i = 0; i < HUE_BUCKETS; i += 1) {
    const vb = vibrantBuckets[i];
    if (vb.weight <= 0.05 || vb.count === 0) continue;
    const avgRgb = [vb.r / vb.weight, vb.g / vb.weight, vb.b / vb.weight];
    const [hue, sat, lum] = rgbToHsl(avgRgb[0], avgRgb[1], avgRgb[2]);
    const meanSat = vb.satSum / vb.weight;
    const score = vb.weight * (0.65 + 0.55 * meanSat);
    scored.push({ idx: i, score, weight: vb.weight, rgb: avgRgb, hue, sat, lum });
  }
  scored.sort((a, b) => b.score - a.score);

  if (isMonoByNonExtreme || isMonoByAll || scored.length === 0) {
    // Tasteful monochrome vinyl palette (crisp silver/graphite with subtle image cast)
    const srcW = neutralWeight > 0.1 ? neutralWeight : allWeight;
    const baseR = srcW > 0 ? (neutralWeight > 0.1 ? neutralR : allR) / srcW : 132;
    const baseG = srcW > 0 ? (neutralWeight > 0.1 ? neutralG : allG) / srcW : 136;
    const baseB = srcW > 0 ? (neutralWeight > 0.1 ? neutralB : allB) / srcW : 144;
    const [h, s, l] = rgbToHsl(baseR, baseG, baseB);
    const subtleSat = clamp(s * 0.45, 0, 0.08);
    const primary = hslToRgb(h, subtleSat, 0.74);
    const secondary = hslToRgb((h + 18) % 360, subtleSat, 0.54);
    const tint = hslToRgb(h, subtleSat, clamp(l, 0.28, 0.52));
    return {
      primary,
      secondary,
      tint,
      isMonochrome: true,
      isFallback: false,
    };
  }

  const top = scored[0];
  const primary = normalizeVibrantRgb(top.rgb);
  const [primaryHue] = rgbToHsl(primary[0], primary[1], primary[2]);

  // Pick strongest distinct secondary cluster >= 35deg away with meaningful presence
  const minSecondaryScore = top.score * 0.12;
  const distinctSecond = scored.find(
    (c) => c !== top && c.score >= minSecondaryScore && hueDistance(c.hue, primaryHue) >= SECONDARY_MIN_HUE_DIST
  );
  const secondary = distinctSecond
    ? normalizeVibrantRgb(distinctSecond.rgb)
    : shiftRgbHue(primary, 28, 0.9, 0.94);

  // Pick dominant surface tone for tint
  let bestArea = null;
  for (let i = 0; i < HUE_BUCKETS; i += 1) {
    const ab = areaBuckets[i];
    if (ab.weight > 0 && (!bestArea || ab.weight > bestArea.weight)) {
      bestArea = ab;
    }
  }
  const tintSource = bestArea && bestArea.weight >= neutralWeight * 0.45
    ? [bestArea.r / bestArea.weight, bestArea.g / bestArea.weight, bestArea.b / bestArea.weight]
    : top.rgb;
  const tint = makeMutedTint(tintSource);

  return {
    primary,
    secondary,
    tint,
    isMonochrome: false,
    isFallback: false,
  };
}

export function defaultAccentRGB() {
  const isEmerald =
    typeof document !== 'undefined' &&
    document.documentElement.getAttribute('data-accent') === 'emerald';
  return isEmerald ? [29, 185, 84] : [250, 36, 60];
}

export function applyAmbientColor(rgb) {
  const [r, g, b] = Array.isArray(rgb) && rgb.length === 3 ? rgb : defaultAccentRGB();
  document.documentElement.style.setProperty('--ambient-rgb', `${clampByte(r)}, ${clampByte(g)}, ${clampByte(b)}`);
}

export function applyAmbientColors(rgb1, rgb2) {
  const primary = Array.isArray(rgb1) && rgb1.length === 3 ? rgb1 : defaultAccentRGB();
  const secondary = Array.isArray(rgb2) && rgb2.length === 3 ? rgb2 : primary;
  const root = document.documentElement.style;
  root.setProperty('--ambient-rgb', `${clampByte(primary[0])}, ${clampByte(primary[1])}, ${clampByte(primary[2])}`);
  root.setProperty('--ambient-rgb-2', `${clampByte(secondary[0])}, ${clampByte(secondary[1])}, ${clampByte(secondary[2])}`);
}

export function extractCoverPalette(url) {
  const raw = String(url || '').trim();
  if (!raw || raw.endsWith('.svg') || raw.startsWith('data:image/svg')) {
    return Promise.resolve(fallbackPalette());
  }

  const safeUrl = resolveCanvasSafeCoverUrl(raw);
  const cached = lruGet(safeUrl);
  if (cached) {
    return Promise.resolve(cached);
  }

  if (inFlightPalettes.has(safeUrl)) {
    return inFlightPalettes.get(safeUrl).then(clonePalette);
  }

  const promise = new Promise((resolve) => {
    const img = new Image();
    img.crossOrigin = 'anonymous';
    img.onload = () => {
      try {
        const canvas = document.createElement('canvas');
        canvas.width = SAMPLE_SIZE;
        canvas.height = SAMPLE_SIZE;
        const ctx = canvas.getContext('2d', { willReadFrequently: true });
        if (!ctx) return resolve(fallbackPalette());
        ctx.drawImage(img, 0, 0, SAMPLE_SIZE, SAMPLE_SIZE);
        const data = ctx.getImageData(0, 0, SAMPLE_SIZE, SAMPLE_SIZE).data;
        const palette = extractPaletteFromImageData(data);
        if (!palette.isFallback) {
          lruSet(safeUrl, palette);
        }
        resolve(palette);
      } catch {
        resolve(fallbackPalette());
      }
    };
    img.onerror = () => resolve(fallbackPalette());
    img.src = safeUrl;
  }).finally(() => {
    inFlightPalettes.delete(safeUrl);
  });

  inFlightPalettes.set(safeUrl, promise);
  return promise.then(clonePalette);
}

export function extractCoverColor(url) {
  return extractCoverPalette(url).then((palette) => palette.primary);
}
