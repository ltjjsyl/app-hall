/**
 * Standards-compliant ISO/IEC 18004 QR Code SVG Encoder (Byte Mode, ECC Level L, Versions 1..6).
 * Generates real, camera-scannable QR codes for mobile preview URLs without external dependencies.
 */

const VERSION_TABLE_L = [
  null,
  { size: 21, total: 26, data: 19, ec: 7, blocks: 1, align: [] },
  { size: 25, total: 44, data: 34, ec: 10, blocks: 1, align: [6, 18] },
  { size: 29, total: 70, data: 55, ec: 15, blocks: 1, align: [6, 22] },
  { size: 33, total: 100, data: 80, ec: 20, blocks: 1, align: [6, 26] },
  { size: 37, total: 134, data: 108, ec: 26, blocks: 1, align: [6, 30] },
  { size: 41, total: 172, data: 136, ec: 18, blocks: 2, align: [6, 34] },
];

// GF(256) tables with primitive polynomial 0x11D
const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) {
    GF_EXP[i] = GF_EXP[i - 255];
  }
})();

function gfMul(a, b) {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function rsGeneratorPoly(degree) {
  let poly = new Uint8Array([1]);
  for (let i = 0; i < degree; i++) {
    const next = new Uint8Array(poly.length + 1);
    const root = GF_EXP[i];
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], root);
    }
    poly = next;
  }
  return poly;
}

function rsEncode(dataBytes, ecLen) {
  const gen = rsGeneratorPoly(ecLen);
  const rem = new Uint8Array(ecLen);
  for (let i = 0; i < dataBytes.length; i++) {
    const factor = dataBytes[i] ^ rem[0];
    for (let j = 0; j < ecLen - 1; j++) {
      rem[j] = rem[j + 1] ^ gfMul(gen[j + 1], factor);
    }
    rem[ecLen - 1] = gfMul(gen[ecLen], factor);
  }
  return rem;
}

export function renderQRCodeSVG(text) {
  const utf8 = new TextEncoder().encode(text);
  let ver = 1;
  while (ver <= 6 && utf8.length + 2 > VERSION_TABLE_L[ver].data) {
    ver++;
  }
  if (ver > 6) {
    // Truncate gracefully only if URL exceeds 134 bytes
    return renderQRCodeSVG(text.slice(0, 120));
  }

  const spec = VERSION_TABLE_L[ver];
  const bits = [];
  const pushBits = (val, len) => {
    for (let i = len - 1; i >= 0; i--) {
      bits.push((val >>> i) & 1);
    }
  };

  // Mode indicator: Byte mode (0100), 8-bit length for V1..V9
  pushBits(0b0100, 4);
  pushBits(utf8.length, 8);
  for (const b of utf8) pushBits(b, 8);

  const maxBits = spec.data * 8;
  const term = Math.min(4, maxBits - bits.length);
  pushBits(0, term);
  while (bits.length % 8 !== 0) bits.push(0);

  const dataCodewords = new Uint8Array(spec.data);
  for (let i = 0; i < bits.length / 8; i++) {
    let byte = 0;
    for (let b = 0; b < 8; b++) byte = (byte << 1) | bits[i * 8 + b];
    dataCodewords[i] = byte;
  }
  const padBytes = [0xec, 0x11];
  for (let i = bits.length / 8, p = 0; i < spec.data; i++, p++) {
    dataCodewords[i] = padBytes[p % 2];
  }

  // Interleave RS blocks
  const blockDataLen = spec.data / spec.blocks;
  const dataBlocks = [];
  const ecBlocks = [];
  for (let b = 0; b < spec.blocks; b++) {
    const slice = dataCodewords.slice(b * blockDataLen, (b + 1) * blockDataLen);
    dataBlocks.push(slice);
    ecBlocks.push(rsEncode(slice, spec.ec));
  }

  const finalCodewords = [];
  for (let i = 0; i < blockDataLen; i++) {
    for (let b = 0; b < spec.blocks; b++) finalCodewords.push(dataBlocks[b][i]);
  }
  for (let i = 0; i < spec.ec; i++) {
    for (let b = 0; b < spec.blocks; b++) finalCodewords.push(ecBlocks[b][i]);
  }

  const N = spec.size;
  const grid = Array.from({ length: N }, () => new Int8Array(N));
  const reserved = Array.from({ length: N }, () => new Uint8Array(N));

  const setModule = (r, c, dark, res = true) => {
    if (r < 0 || r >= N || c < 0 || c >= N) return;
    grid[r][c] = dark ? 1 : 0;
    if (res) reserved[r][c] = 1;
  };

  const placeFinder = (top, left) => {
    for (let r = -1; r <= 7; r++) {
      for (let c = -1; c <= 7; c++) {
        const inOuter = r >= 0 && r <= 6 && c >= 0 && c <= 6;
        const onRing = r === 0 || r === 6 || c === 0 || c === 6;
        const inCore = r >= 2 && r <= 4 && c >= 2 && c <= 4;
        setModule(top + r, left + c, inOuter && (onRing || inCore), true);
      }
    }
  };

  placeFinder(0, 0);
  placeFinder(0, N - 7);
  placeFinder(N - 7, 0);

  // Alignment patterns
  for (const ar of spec.align) {
    for (const ac of spec.align) {
      if (reserved[ar][ac]) continue;
      for (let r = -2; r <= 2; r++) {
        for (let c = -2; c <= 2; c++) {
          const dark = Math.max(Math.abs(r), Math.abs(c)) !== 1;
          setModule(ar + r, ac + c, dark, true);
        }
      }
    }
  }

  // Timing patterns
  for (let i = 8; i < N - 8; i++) {
    if (!reserved[6][i]) setModule(6, i, i % 2 === 0, true);
    if (!reserved[i][6]) setModule(i, 6, i % 2 === 0, true);
  }

  // Dark module & reserve format info positions
  setModule(4 * ver + 9, 8, true, true);
  for (let i = 0; i < 9; i++) {
    if (!reserved[8][i]) reserved[8][i] = 1;
    if (!reserved[i][8]) reserved[i][8] = 1;
  }
  for (let i = 0; i < 8; i++) {
    reserved[8][N - 1 - i] = 1;
    reserved[N - 1 - i][8] = 1;
  }

  // Zig-zag data placement with Mask 0: (r + c) % 2 === 0
  const streamBits = [];
  for (const cw of finalCodewords) {
    for (let b = 7; b >= 0; b--) streamBits.push((cw >>> b) & 1);
  }

  let bitIdx = 0;
  let upward = true;
  for (let col = N - 1; col > 0; col -= 2) {
    if (col === 6) col--;
    for (let step = 0; step < N; step++) {
      const r = upward ? N - 1 - step : step;
      for (let dx = 0; dx < 2; dx++) {
        const c = col - dx;
        if (reserved[r][c]) continue;
        let bit = bitIdx < streamBits.length ? streamBits[bitIdx++] : 0;
        if ((r + c) % 2 === 0) bit ^= 1; // Mask 0
        grid[r][c] = bit;
      }
    }
    upward = !upward;
  }

  // Format bits for ECC Level L (01) + Mask 0 (000) => BCH+XOR = 0x77C4
  const fmt = 0x77c4;
  const fmtBit = (i) => (fmt >>> i) & 1;

  for (let i = 0; i <= 5; i++) grid[8][i] = fmtBit(14 - i);
  grid[8][7] = fmtBit(8);
  grid[8][8] = fmtBit(7);
  grid[7][8] = fmtBit(6);
  for (let i = 0; i <= 5; i++) grid[5 - i][8] = fmtBit(5 - i);

  for (let i = 0; i < 7; i++) grid[N - 1 - i][8] = fmtBit(14 - i);
  for (let i = 0; i < 8; i++) grid[8][N - 8 + i] = fmtBit(7 - i);

  const quiet = 2;
  const total = N + quiet * 2;
  let path = "";
  for (let r = 0; r < N; r++) {
    for (let c = 0; c < N; c++) {
      if (grid[r][c]) {
        path += `M${c + quiet},${r + quiet}h1v1h-1z`;
      }
    }
  }

  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${total} ${total}" shape-rendering="crispEdges" aria-label="Mobile Preview QR Code"><rect width="${total}" height="${total}" fill="#ffffff"/><path d="${path}" fill="#111827"/></svg>`;
}
