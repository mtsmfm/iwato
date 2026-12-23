import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const subsetFont = require('subset-font');

// Bump this prefix (and web/styles.css URLs) if subset ranges change: fonts are cached immutable for 1 year.
const PREFIX = 'moralerspace-neon-hw-2.0.0';
const SUBSET_ORDER = ['extra', 'cjk2', 'jis1', 'kana', 'base'];

const BASE_RANGES = [
  [0x0000, 0x00ff],
  [0x2000, 0x206f],
  [0x2190, 0x22ff],
  [0x2460, 0x27bf],
];
const KANA_RANGES = [
  [0x3000, 0x30ff],
  [0x31f0, 0x31ff],
  [0xff00, 0xffef],
];
const CJK_RANGES = [
  [0x3400, 0x4dbf],
  [0x4e00, 0x9fff],
  [0xf900, 0xfaff],
];

function inRanges(cp, ranges) {
  for (const [start, end] of ranges) {
    if (cp >= start && cp <= end) return true;
  }
  return false;
}

// JIS X 0208 Level 1 Kanji: ku 16..46 (ten 1..94) and ku 47 (ten 1..51), 2,965 kanji.
function jisLevel1Set() {
  const dec = new TextDecoder('euc-jp', { fatal: true });
  const set = new Set();
  for (let ku = 16; ku <= 47; ku++) {
    const maxTen = ku === 47 ? 51 : 94;
    for (let ten = 1; ten <= maxTen; ten++) {
      const ch = dec.decode(new Uint8Array([0xa0 + ku, 0xa0 + ten]));
      set.add(ch.codePointAt(0));
    }
  }
  if (set.size !== 2965) {
    throw new Error(`expected 2965 JIS Level 1 kanji, got ${set.size}`);
  }
  return set;
}

// Extracts all mapped Unicode codepoints from a TrueType/OpenType cmap table (formats 4 and 12).
function readCmap(buf) {
  const view = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);
  const numTables = view.getUint16(4);
  let cmapOffset = 0;
  for (let i = 0; i < numTables; i++) {
    const off = 12 + i * 16;
    if (buf.toString('ascii', off, off + 4) === 'cmap') {
      cmapOffset = view.getUint32(off + 8);
      break;
    }
  }
  if (!cmapOffset) throw new Error('missing cmap table');
  const numSubtables = view.getUint16(cmapOffset + 2);
  const cps = new Set();
  for (let i = 0; i < numSubtables; i++) {
    const off = cmapOffset + 4 + i * 8;
    const platformID = view.getUint16(off);
    const subOff = cmapOffset + view.getUint32(off + 4);
    const format = view.getUint16(subOff);
    if (platformID !== 0 && platformID !== 3) continue;
    if (format === 12) {
      const nGroups = view.getUint32(subOff + 12);
      for (let g = 0; g < nGroups; g++) {
        const go = subOff + 16 + g * 12;
        const start = view.getUint32(go);
        const end = view.getUint32(go + 4);
        for (let cp = start; cp <= end; cp++) cps.add(cp);
      }
    } else if (format === 4) {
      const segCount = view.getUint16(subOff + 6) / 2;
      const endOff = subOff + 14;
      const startOff = endOff + segCount * 2 + 2;
      const deltaOff = startOff + segCount * 2;
      const rangeOff = deltaOff + segCount * 2;
      for (let s = 0; s < segCount; s++) {
        const end = view.getUint16(endOff + s * 2);
        const start = view.getUint16(startOff + s * 2);
        if (start === 0xffff && end === 0xffff) continue;
        const delta = view.getInt16(deltaOff + s * 2);
        const ro = view.getUint16(rangeOff + s * 2);
        for (let cp = start; cp <= end; cp++) {
          let gid;
          if (ro === 0) {
            gid = (cp + delta) & 0xffff;
          } else {
            gid = view.getUint16(rangeOff + s * 2 + ro + (cp - start) * 2);
            if (gid !== 0) gid = (gid + delta) & 0xffff;
          }
          if (gid !== 0) cps.add(cp);
        }
      }
    }
  }
  if (cps.size === 0) throw new Error('empty cmap');
  return [...cps].sort((a, b) => a - b);
}

function partition(codepoints, jis1) {
  const subsets = { base: [], kana: [], jis1: [], cjk2: [], extra: [] };
  for (const cp of codepoints) {
    if (inRanges(cp, BASE_RANGES)) subsets.base.push(cp);
    else if (inRanges(cp, KANA_RANGES)) subsets.kana.push(cp);
    else if (jis1.has(cp)) subsets.jis1.push(cp);
    else if (inRanges(cp, CJK_RANGES)) subsets.cjk2.push(cp);
    else subsets.extra.push(cp);
  }
  const seen = new Set();
  for (const [name, list] of Object.entries(subsets)) {
    if (list.length === 0) throw new Error(`subset ${name} is empty`);
    for (const cp of list) {
      if (seen.has(cp)) throw new Error(`duplicate codepoint U+${cp.toString(16)} in ${name}`);
      seen.add(cp);
    }
  }
  if (seen.size !== codepoints.length) {
    throw new Error(`subset union size ${seen.size} != cmap size ${codepoints.length}`);
  }
  for (const cp of codepoints) {
    if (!seen.has(cp)) throw new Error(`dropped codepoint U+${cp.toString(16)}`);
  }
  return subsets;
}

function toUnicodeRange(codepoints) {
  const parts = [];
  for (let i = 0; i < codepoints.length; i++) {
    const start = codepoints[i];
    let end = start;
    while (i + 1 < codepoints.length && codepoints[i + 1] === end + 1) {
      i++;
      end = codepoints[i];
    }
    const fmt = (cp) => cp.toString(16).toUpperCase().padStart(4, '0');
    parts.push(start === end ? `U+${fmt(start)}` : `U+${fmt(start)}-${fmt(end)}`);
  }
  return parts.join(',');
}

function codepointsToString(codepoints) {
  const chunks = [];
  for (let i = 0; i < codepoints.length; i += 4096) {
    chunks.push(String.fromCodePoint(...codepoints.slice(i, i + 4096)));
  }
  return chunks.join('');
}

function checkCssRanges(cssPath, rangesOut) {
  const css = fs.readFileSync(cssPath, 'utf8');
  const rules = [...css.matchAll(/@font-face\{([^}]+)\}/g)]
    .map((m) => m[1])
    .filter((r) => r.includes(`${PREFIX}-`));
  for (const family of ['Moralerspace Neon HW', 'Iwato Term']) {
    for (const [weight, num] of [['regular', '400'], ['bold', '700']]) {
      const group = rules.filter(
        (r) => r.includes(`font-family:"${family}"`) && r.includes(`font-weight:${num}`)
      );
      const gotOrder = group.map((r) => {
        const m = r.match(new RegExp(`${PREFIX}-${weight}-([a-z0-9]+)\\.woff2`));
        return m ? m[1] : null;
      });
      if (JSON.stringify(gotOrder) !== JSON.stringify(SUBSET_ORDER)) {
        throw new Error(`${cssPath}: ${family} ${weight} subset order ${JSON.stringify(gotOrder)} != ${JSON.stringify(SUBSET_ORDER)}`);
      }
      for (let i = 0; i < SUBSET_ORDER.length; i++) {
        const name = SUBSET_ORDER[i];
        const urMatch = group[i].match(/unicode-range:([^;]+)/);
        const gotUr = urMatch ? urMatch[1].replace(/\s+/g, '') : '';
        const wantUr = rangesOut[weight][name];
        if (gotUr !== wantUr) {
          throw new Error(`${cssPath}: ${family} ${weight}-${name} unicode-range does not match generated subset`);
        }
      }
    }
  }
}

async function main() {
  const args = process.argv.slice(2);
  let printRanges = false;
  let checkCss = '';
  const pos = [];
  for (let i = 0; i < args.length; i++) {
    if (args[i] === '--print-ranges') {
      printRanges = true;
    } else if (args[i] === '--check-css') {
      checkCss = args[++i] || '';
      if (!checkCss) throw new Error('--check-css requires a path');
    } else if (args[i].startsWith('--')) {
      throw new Error(`unknown option: ${args[i]}`);
    } else {
      pos.push(args[i]);
    }
  }
  if (pos.length !== 3) {
    console.error('usage: node subset.mjs <regular.ttf> <bold.ttf> <out-dir> [--print-ranges] [--check-css <styles.css>]');
    process.exit(2);
  }
  const [regularPath, boldPath, outDir] = pos;
  fs.mkdirSync(outDir, { recursive: true });
  const jis1 = jisLevel1Set();
  const weights = [
    ['regular', regularPath],
    ['bold', boldPath],
  ];
  const rangesOut = {};
  for (const [weight, ttfPath] of weights) {
    const ttf = fs.readFileSync(ttfPath);
    const cmap = readCmap(ttf);
    const subsets = partition(cmap, jis1);
    rangesOut[weight] = {
      base: 'U+0000-00FF,U+2000-206F,U+2190-22FF,U+2460-27BF',
      kana: 'U+3000-30FF,U+31F0-31FF,U+FF00-FFEF',
      jis1: toUnicodeRange(subsets.jis1),
      cjk2: 'U+3400-4DBF,U+4E00-9FFF,U+F900-FAFF',
      extra: toUnicodeRange(subsets.extra),
    };
    for (const name of ['base', 'kana', 'jis1', 'cjk2', 'extra']) {
      const text = codepointsToString(subsets[name]);
      const woff2 = await subsetFont(ttf, text, { targetFormat: 'woff2' });
      if (woff2.length < 4 || woff2.toString('ascii', 0, 4) !== 'wOF2') {
        throw new Error(`invalid woff2 output for ${weight}-${name}`);
      }
      const outPath = path.join(outDir, `${PREFIX}-${weight}-${name}.woff2`);
      fs.writeFileSync(outPath, woff2);
    }
  }
  if (checkCss) {
    checkCssRanges(checkCss, rangesOut);
  }
  if (printRanges) {
    process.stdout.write(JSON.stringify(rangesOut, null, 2) + '\n');
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
