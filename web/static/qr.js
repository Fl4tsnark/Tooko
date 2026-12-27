/**
 * MIT License
 *
 * Copyright (c) 2026 Tooko contributors
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy
 * of this software and associated documentation files (the "Software"), to deal
 * in the Software without restriction, including without limitation the rights
 * to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
 * copies of the Software, and to permit persons to whom the Software is
 * furnished to do so, subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
 * FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
 * AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
 * LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
 * OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
 * SOFTWARE.
 */

const ECC_LEVEL_L_FORMAT_BITS = 0b01;
const MAX_VERSION = 10;

// Versions 1-10, ECC level L. Block entries are [blockCount, dataCodewordsPerBlock].
const VERSION_SPECS = [
  null,
  { size: 21, totalCodewords: 26, dataCodewords: 19, eccPerBlock: 7, blocks: [[1, 19]], align: [] },
  { size: 25, totalCodewords: 44, dataCodewords: 34, eccPerBlock: 10, blocks: [[1, 34]], align: [6, 18] },
  { size: 29, totalCodewords: 70, dataCodewords: 55, eccPerBlock: 15, blocks: [[1, 55]], align: [6, 22] },
  { size: 33, totalCodewords: 100, dataCodewords: 80, eccPerBlock: 20, blocks: [[1, 80]], align: [6, 26] },
  { size: 37, totalCodewords: 134, dataCodewords: 108, eccPerBlock: 26, blocks: [[1, 108]], align: [6, 30] },
  { size: 41, totalCodewords: 172, dataCodewords: 136, eccPerBlock: 18, blocks: [[2, 68]], align: [6, 34] },
  { size: 45, totalCodewords: 196, dataCodewords: 156, eccPerBlock: 20, blocks: [[2, 78]], align: [6, 22, 38] },
  { size: 49, totalCodewords: 242, dataCodewords: 194, eccPerBlock: 24, blocks: [[2, 97]], align: [6, 24, 42] },
  { size: 53, totalCodewords: 292, dataCodewords: 232, eccPerBlock: 30, blocks: [[2, 116]], align: [6, 26, 46] },
  { size: 57, totalCodewords: 346, dataCodewords: 274, eccPerBlock: 18, blocks: [[2, 68], [2, 69]], align: [6, 28, 50] },
];

const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
{
  let value = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = value;
    GF_LOG[value] = i;
    value <<= 1;
    if (value & 0x100) value ^= 0x11d; // Primitive polynomial x^8 + x^4 + x^3 + x^2 + 1
  }
  for (let i = 255; i < GF_EXP.length; i++) {
    GF_EXP[i] = GF_EXP[i - 255];
  }
}

function gfMultiply(a, b) {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function reedSolomonGenerator(degree) {
  // Coefficients for x^degree + g[0]x^(degree-1) + ... + g[degree-1].
  let generator = [1];
  for (let i = 0; i < degree; i++) {
    const root = GF_EXP[i];
    const next = new Array(generator.length + 1).fill(0);
    for (let j = 0; j < generator.length; j++) {
      next[j] ^= generator[j];
      next[j + 1] ^= gfMultiply(generator[j], root);
    }
    generator = next;
  }
  return generator;
}

function reedSolomonRemainder(data, generator) {
  const degree = generator.length - 1;
  const remainder = new Array(degree).fill(0);
  for (const byte of data) {
    const factor = byte ^ remainder[0];
    for (let i = 0; i < degree - 1; i++) {
      remainder[i] = remainder[i + 1];
    }
    remainder[degree - 1] = 0;
    if (factor !== 0) {
      for (let i = 1; i <= degree; i++) {
        remainder[i - 1] ^= gfMultiply(generator[i], factor);
      }
    }
  }
  return remainder;
}

function getBit(value, index) {
  return ((value >>> index) & 1) !== 0;
}

function chooseVersion(byteLength) {
  for (let version = 1; version <= MAX_VERSION; version++) {
    const spec = VERSION_SPECS[version];
    const countBits = version <= 9 ? 8 : 16;
    const capacityBits = spec.dataCodewords * 8 - 4 - countBits;
    if (byteLength * 8 <= capacityBits && byteLength < 2 ** countBits) {
      return version;
    }
  }
  throw new RangeError('QR input too long (maximum 271 UTF-8 bytes for versions 1-10, ECC L)');
}

function buildDataCodewords(bytes, version) {
  const spec = VERSION_SPECS[version];
  const countBits = version <= 9 ? 8 : 16;
  const capacityBits = spec.dataCodewords * 8;
  const bits = [];

  const appendBits = (value, length) => {
    for (let i = length - 1; i >= 0; i--) {
      bits.push((value >>> i) & 1);
    }
  };

  appendBits(0b0100, 4); // Byte mode
  appendBits(bytes.length, countBits);
  for (const byte of bytes) appendBits(byte, 8);

  for (let i = 0; i < 4 && bits.length < capacityBits; i++) bits.push(0);
  while (bits.length % 8 !== 0) bits.push(0);

  let padByte = 0xec;
  while (bits.length < capacityBits) {
    appendBits(padByte, 8);
    padByte = padByte === 0xec ? 0x11 : 0xec;
  }

  const codewords = [];
  for (let i = 0; i < bits.length; i += 8) {
    let byte = 0;
    for (let j = 0; j < 8; j++) byte = (byte << 1) | bits[i + j];
    codewords.push(byte);
  }
  return codewords;
}

function buildInterleavedCodewords(dataCodewords, version) {
  const spec = VERSION_SPECS[version];
  const generator = reedSolomonGenerator(spec.eccPerBlock);
  const blocks = [];
  let offset = 0;

  for (const [count, dataLength] of spec.blocks) {
    for (let i = 0; i < count; i++) {
      const data = dataCodewords.slice(offset, offset + dataLength);
      offset += dataLength;
      blocks.push({
        data,
        ecc: reedSolomonRemainder(data, generator),
      });
    }
  }

  if (offset !== dataCodewords.length) {
    throw new Error('QR block layout mismatch');
  }

  const result = [];
  const maxDataLength = Math.max(...blocks.map((block) => block.data.length));
  for (let i = 0; i < maxDataLength; i++) {
    for (const block of blocks) {
      if (i < block.data.length) result.push(block.data[i]);
    }
  }
  for (let i = 0; i < spec.eccPerBlock; i++) {
    for (const block of blocks) result.push(block.ecc[i]);
  }

  if (result.length !== spec.totalCodewords) {
    throw new Error('QR codeword count mismatch');
  }
  return result;
}

function createMatrix(size) {
  return Array.from({ length: size }, () => new Array(size).fill(false));
}

function reserveFunctionMatrix(size) {
  return Array.from({ length: size }, () => new Array(size).fill(false));
}

function setFunctionModule(matrix, isFunction, x, y, dark) {
  matrix[y][x] = Boolean(dark);
  isFunction[y][x] = true;
}

function drawFinder(matrix, isFunction, originX, originY) {
  for (let dy = -1; dy <= 7; dy++) {
    for (let dx = -1; dx <= 7; dx++) {
      const x = originX + dx;
      const y = originY + dy;
      if (x < 0 || x >= matrix.length || y < 0 || y >= matrix.length) continue;
      let dark = false;
      if (dx >= 0 && dx <= 6 && dy >= 0 && dy <= 6) {
        if (dx === 0 || dx === 6 || dy === 0 || dy === 6) {
          dark = true;
        } else if (dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4) {
          dark = true;
        }
      }
      setFunctionModule(matrix, isFunction, x, y, dark);
    }
  }
}

function drawAlignment(matrix, isFunction, centerX, centerY) {
  for (let dy = -2; dy <= 2; dy++) {
    for (let dx = -2; dx <= 2; dx++) {
      const distance = Math.max(Math.abs(dx), Math.abs(dy));
      setFunctionModule(matrix, isFunction, centerX + dx, centerY + dy, distance !== 1);
    }
  }
}

function drawFormatBits(matrix, size, mask) {
  const data = (ECC_LEVEL_L_FORMAT_BITS << 3) | mask;
  let remainder = data;
  for (let i = 0; i < 10; i++) {
    remainder = (remainder << 1) ^ ((remainder >>> 9) * 0x537);
  }
  const bits = ((data << 10) | remainder) ^ 0x5412;

  for (let i = 0; i <= 5; i++) matrix[i][8] = getBit(bits, i);
  matrix[7][8] = getBit(bits, 6);
  matrix[8][8] = getBit(bits, 7);
  matrix[8][7] = getBit(bits, 8);
  for (let i = 9; i < 15; i++) matrix[8][14 - i] = getBit(bits, i);

  for (let i = 0; i < 8; i++) matrix[8][size - 1 - i] = getBit(bits, i);
  for (let i = 8; i < 15; i++) matrix[size - 15 + i][8] = getBit(bits, i);
  matrix[size - 8][8] = true;
}

function drawVersionBits(matrix, version) {
  if (version < 7) return;
  const size = matrix.length;
  let remainder = version;
  for (let i = 0; i < 12; i++) {
    remainder = (remainder << 1) ^ ((remainder >>> 11) * 0x1f25);
  }
  const bits = (version << 12) | remainder;
  for (let i = 0; i < 18; i++) {
    const dark = getBit(bits, i);
    const a = size - 11 + (i % 3);
    const b = Math.floor(i / 3);
    matrix[b][a] = dark;
    matrix[a][b] = dark;
  }
}

function drawFunctionPatterns(matrix, isFunction, version) {
  const size = matrix.length;
  drawFinder(matrix, isFunction, 0, 0);
  drawFinder(matrix, isFunction, size - 7, 0);
  drawFinder(matrix, isFunction, 0, size - 7);

  for (let i = 8; i < size - 8; i++) {
    setFunctionModule(matrix, isFunction, i, 6, i % 2 === 0);
    setFunctionModule(matrix, isFunction, 6, i, i % 2 === 0);
  }

  const centers = VERSION_SPECS[version].align;
  for (let i = 0; i < centers.length; i++) {
    for (let j = 0; j < centers.length; j++) {
      if (
        (i === 0 && j === 0) ||
        (i === centers.length - 1 && j === 0) ||
        (i === 0 && j === centers.length - 1)
      ) {
        continue;
      }
      drawAlignment(matrix, isFunction, centers[i], centers[j]);
    }
  }

  // Reserve format modules before placing data; the selected mask rewrites their values later.
  drawFormatBits(matrix, size, 0);
  for (let i = 0; i <= 8; i++) {
    if (i === 6) continue;
    isFunction[i][8] = true;
    isFunction[8][i] = true;
  }
  for (let i = 0; i < 8; i++) isFunction[8][size - 1 - i] = true;
  for (let i = 0; i < 7; i++) isFunction[size - 1 - i][8] = true;
  isFunction[size - 8][8] = true;

  drawVersionBits(matrix, version);
  if (version >= 7) {
    for (let i = 0; i < 18; i++) {
      const a = size - 11 + (i % 3);
      const b = Math.floor(i / 3);
      isFunction[b][a] = true;
      isFunction[a][b] = true;
    }
  }
}

function placeDataBits(matrix, isFunction, codewords) {
  const size = matrix.length;
  let bitIndex = 0;
  const totalBits = codewords.length * 8;

  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    const upward = ((right + 1) & 2) === 0;
    for (let vertical = 0; vertical < size; vertical++) {
      const y = upward ? size - 1 - vertical : vertical;
      for (let offset = 0; offset < 2; offset++) {
        const x = right - offset;
        if (isFunction[y][x] || bitIndex >= totalBits) continue;
        const byte = codewords[bitIndex >>> 3];
        matrix[y][x] = ((byte >>> (7 - (bitIndex & 7))) & 1) !== 0;
        bitIndex++;
      }
    }
  }

  if (bitIndex !== totalBits) {
    throw new Error('QR data placement incomplete');
  }
}

function maskApplies(mask, x, y) {
  switch (mask) {
    case 0:
      return (x + y) % 2 === 0;
    case 1:
      return y % 2 === 0;
    case 2:
      return x % 3 === 0;
    case 3:
      return (x + y) % 3 === 0;
    case 4:
      return (Math.floor(y / 2) + Math.floor(x / 3)) % 2 === 0;
    case 5:
      return ((x * y) % 2) + ((x * y) % 3) === 0;
    case 6:
      return (((x * y) % 2) + ((x * y) % 3)) % 2 === 0;
    case 7:
      return (((x + y) % 2) + ((x * y) % 3)) % 2 === 0;
    default:
      return false;
  }
}

function applyMask(matrix, isFunction, mask) {
  const size = matrix.length;
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      if (!isFunction[y][x] && maskApplies(mask, x, y)) {
        matrix[y][x] = !matrix[y][x];
      }
    }
  }
}

function addRunHistory(runLength, history, size) {
  let length = runLength;
  if (history[0] === 0) length += size;
  history.pop();
  history.unshift(length);
}

function countFinderPatterns(history) {
  const n = history[1];
  const core =
    n > 0 &&
    history[2] === n &&
    history[3] === n * 3 &&
    history[4] === n &&
    history[5] === n;
  return (
    (core && history[0] >= n * 4 && history[6] >= n ? 1 : 0) +
    (core && history[6] >= n * 4 && history[0] >= n ? 1 : 0)
  );
}

function penaltyForLine(line, size) {
  let score = 0;
  let runColor = false;
  let runLength = 0;
  const history = [0, 0, 0, 0, 0, 0, 0];

  for (let i = 0; i < size; i++) {
    if (line[i] === runColor) {
      runLength++;
      if (runLength === 5) score += 3;
      else if (runLength > 5) score += 1;
    } else {
      addRunHistory(runLength, history, size);
      if (!runColor) score += countFinderPatterns(history) * 40;
      runColor = line[i];
      runLength = 1;
    }
  }

  if (runColor) {
    addRunHistory(runLength, history, size);
    runLength = 0;
  }
  runLength += size;
  addRunHistory(runLength, history, size);
  score += countFinderPatterns(history) * 40;
  return score;
}

function penaltyScore(matrix) {
  const size = matrix.length;
  let score = 0;
  let darkCount = 0;

  for (let y = 0; y < size; y++) {
    score += penaltyForLine(matrix[y], size);
    for (let x = 0; x < size; x++) {
      if (matrix[y][x]) darkCount++;
    }
  }
  for (let x = 0; x < size; x++) {
    const column = new Array(size);
    for (let y = 0; y < size; y++) column[y] = matrix[y][x];
    score += penaltyForLine(column, size);
  }

  for (let y = 0; y < size - 1; y++) {
    for (let x = 0; x < size - 1; x++) {
      const color = matrix[y][x];
      if (
        color === matrix[y][x + 1] &&
        color === matrix[y + 1][x] &&
        color === matrix[y + 1][x + 1]
      ) {
        score += 3;
      }
    }
  }

  const total = size * size;
  score += Math.floor(Math.abs(darkCount * 20 - total * 10) / total) * 10;
  return score;
}

function cloneMatrix(matrix) {
  return matrix.map((row) => row.slice());
}

export function generateQRMatrix(text) {
  const bytes = new TextEncoder().encode(String(text ?? ''));
  const version = chooseVersion(bytes.length);
  const spec = VERSION_SPECS[version];
  const size = spec.size;

  const dataCodewords = buildDataCodewords(bytes, version);
  const codewords = buildInterleavedCodewords(dataCodewords, version);

  const base = createMatrix(size);
  const isFunction = reserveFunctionMatrix(size);
  drawFunctionPatterns(base, isFunction, version);
  placeDataBits(base, isFunction, codewords);

  let bestMatrix = null;
  let bestPenalty = Infinity;
  for (let mask = 0; mask < 8; mask++) {
    const candidate = cloneMatrix(base);
    applyMask(candidate, isFunction, mask);
    drawFormatBits(candidate, size, mask);
    const penalty = penaltyScore(candidate);
    if (penalty < bestPenalty) {
      bestPenalty = penalty;
      bestMatrix = candidate;
    }
  }
  return bestMatrix;
}

export function renderQRSvg(text, { size = 148, margin = 2 } = {}) {
  const matrix = generateQRMatrix(text);
  const modules = matrix.length;
  const quiet = Number.isFinite(Number(margin)) ? Math.max(0, Math.floor(Number(margin))) : 2;
  const width = Number.isFinite(Number(size)) && Number(size) > 0 ? Number(size) : 148;
  const viewBoxSize = modules + quiet * 2;

  let pathData = '';
  for (let y = 0; y < modules; y++) {
    let x = 0;
    while (x < modules) {
      if (!matrix[y][x]) {
        x++;
        continue;
      }
      let run = 1;
      while (x + run < modules && matrix[y][x + run]) run++;
      pathData += `M${x + quiet} ${y + quiet}h${run}v1h-${run}z`;
      x += run;
    }
  }

  return (
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${viewBoxSize} ${viewBoxSize}" ` +
    `width="${width}" height="${width}" role="img" aria-label="QR Code">` +
    `<rect width="${viewBoxSize}" height="${viewBoxSize}" fill="#ffffff"/>` +
    `<path fill="#111111" d="${pathData}"/></svg>`
  );
}
