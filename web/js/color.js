/**
 * Lightweight client-side cover color extractor for Spotify-style dynamic ambient gradients.
 * Samples an image on an offscreen 16x16 canvas and returns a balanced [r, g, b] tuple.
 */
const colorCache = new Map();

export function defaultAccentRGB() {
  const isSpotify = document.documentElement.getAttribute('data-accent') === 'spotify';
  return isSpotify ? [29, 185, 84] : [250, 36, 60];
}

export function applyAmbientColor(rgb) {
  const [r, g, b] = Array.isArray(rgb) && rgb.length === 3 ? rgb : defaultAccentRGB();
  document.documentElement.style.setProperty('--ambient-rgb', `${r}, ${g}, ${b}`);
}

export function extractCoverColor(url) {
  if (!url || url.endsWith('.svg')) {
    return Promise.resolve(defaultAccentRGB());
  }
  if (colorCache.has(url)) {
    return Promise.resolve(colorCache.get(url));
  }

  return new Promise((resolve) => {
    const img = new Image();
    img.crossOrigin = 'anonymous';
    img.onload = () => {
      try {
        const canvas = document.createElement('canvas');
        canvas.width = 16;
        canvas.height = 16;
        const ctx = canvas.getContext('2d', { willReadFrequently: true });
        if (!ctx) return resolve(defaultAccentRGB());
        ctx.drawImage(img, 0, 0, 16, 16);
        const data = ctx.getImageData(0, 0, 16, 16).data;

        let rSum = 0;
        let gSum = 0;
        let bSum = 0;
        let weightSum = 0;

        for (let i = 0; i < data.length; i += 4) {
          const r = data[i];
          const g = data[i + 1];
          const b = data[i + 2];
          const a = data[i + 3];
          if (a < 128) continue;

          const max = Math.max(r, g, b);
          const min = Math.min(r, g, b);
          const sat = max === 0 ? 0 : (max - min) / max;
          const lum = (0.299 * r + 0.587 * g + 0.114 * b) / 255;
          // Prefer vivid, mid-brightness pixels like Spotify's ambient header palette
          if (lum < 0.08 || lum > 0.92) continue;
          const weight = 0.35 + sat * 1.65;
          rSum += r * weight;
          gSum += g * weight;
          bSum += b * weight;
          weightSum += weight;
        }

        if (weightSum < 0.1) {
          const fallback = defaultAccentRGB();
          colorCache.set(url, fallback);
          return resolve(fallback);
        }

        const rgb = [
          Math.round(Math.min(230, Math.max(36, rSum / weightSum))),
          Math.round(Math.min(230, Math.max(36, gSum / weightSum))),
          Math.round(Math.min(230, Math.max(36, bSum / weightSum))),
        ];
        if (colorCache.size > 120) {
          const firstKey = colorCache.keys().next().value;
          colorCache.delete(firstKey);
        }
        colorCache.set(url, rgb);
        resolve(rgb);
      } catch {
        resolve(defaultAccentRGB());
      }
    };
    img.onerror = () => resolve(defaultAccentRGB());
    img.src = url;
  });
}
