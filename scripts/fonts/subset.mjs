import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const subsetFont = require('subset-font');
const fontverter = createRequire(require.resolve('subset-font'))('fontverter');

// Iwato Mono is derived from Moralerspace Neon HW 2.0.0 under SIL OFL-1.1 and
// renamed per Condition 3 (Reserved Font Name "Moralerspace").
// Bump this prefix (and web/styles.css URLs) whenever generated font hashes change: fonts are cached immutable for 1 year.
const PREFIX = 'iwato-mono-2.0.0';
const SUBSET_ORDER = ['extra', 'cjk2', 'jis1', 'kana', 'base'];

// OpenType nameIDs carrying copyright, version, author/vendor, and license
// metadata must be preserved unchanged under SIL OFL-1.1 Condition 2; all
// other nameIDs (1, 2, 3, 4, 6, 16, 17, 18, 20, 21, 22, ...) have the
// Reserved Font Name replaced per Condition 3.
const PRESERVED_METADATA_NAME_IDS = new Set([0, 5, 7, 8, 9, 10, 11, 12, 13, 14]);
const PRESERVE_SUBSET_NAME_IDS = [0, 13, 14];
const UTF16BE = new TextDecoder('utf-16be');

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

function calcTableChecksum(buf, offset = 0, length = buf.length - offset) {
  let sum = 0;
  const end = offset + length;
  let i = offset;
  for (; i + 4 <= end; i += 4) {
    sum = (sum + buf.readUInt32BE(i)) >>> 0;
  }
  if (i < end) {
    let tail = 0;
    for (let j = 0; j < 4; j++) {
      tail = (tail << 8) | (i + j < end ? buf[i + j] : 0);
    }
    sum = (sum + (tail >>> 0)) >>> 0;
  }
  return sum >>> 0;
}

function parseSFNT(buf) {
  if (buf.length < 12) throw new Error('truncated SFNT header');
  const sfntVersion = buf.readUInt32BE(0);
  if (sfntVersion !== 0x00010000 && sfntVersion !== 0x4f54544f && sfntVersion !== 0x74727565) {
    throw new Error(`unsupported SFNT version: 0x${sfntVersion.toString(16)}`);
  }
  const numTables = buf.readUInt16BE(4);
  if (12 + numTables * 16 > buf.length) throw new Error('truncated SFNT table directory');
  const tables = [];
  for (let i = 0; i < numTables; i++) {
    const off = 12 + i * 16;
    const tag = buf.toString('ascii', off, off + 4);
    const checkSum = buf.readUInt32BE(off + 4);
    const offset = buf.readUInt32BE(off + 8);
    const length = buf.readUInt32BE(off + 12);
    if (offset + length > buf.length) {
      throw new Error(`SFNT table ${tag} exceeds buffer bounds`);
    }
    tables.push({ tag, checkSum, offset, length });
  }
  return { sfntVersion, tables };
}

function parseNameTable(buf) {
  const { tables } = parseSFNT(buf);
  const nameEntry = tables.find((t) => t.tag === 'name');
  if (!nameEntry) throw new Error('missing name table');
  const table = buf.subarray(nameEntry.offset, nameEntry.offset + nameEntry.length);
  if (table.length < 6) throw new Error('truncated name table');
  const format = table.readUInt16BE(0);
  if (format !== 0 && format !== 1) throw new Error(`unsupported name table format: ${format}`);
  const count = table.readUInt16BE(2);
  const storageOffset = table.readUInt16BE(4);
  const recordsEnd = 6 + count * 12;
  if (recordsEnd > table.length || storageOffset > table.length) {
    throw new Error('truncated name table records');
  }
  const records = [];
  for (let i = 0; i < count; i++) {
    const off = 6 + i * 12;
    const platformID = table.readUInt16BE(off);
    const encodingID = table.readUInt16BE(off + 2);
    const languageID = table.readUInt16BE(off + 4);
    const nameID = table.readUInt16BE(off + 6);
    const length = table.readUInt16BE(off + 8);
    const stringOffset = table.readUInt16BE(off + 10);
    const start = storageOffset + stringOffset;
    if (start + length > table.length) {
      throw new Error(`name record ${i} (nameID=${nameID}) exceeds table bounds`);
    }
    records.push({
      platformID,
      encodingID,
      languageID,
      nameID,
      rawBytes: Buffer.from(table.subarray(start, start + length)),
    });
  }
  const langTags = [];
  if (format === 1) {
    if (recordsEnd + 2 > table.length) throw new Error('truncated name format 1 langTagCount');
    const langTagCount = table.readUInt16BE(recordsEnd);
    const langTagsEnd = recordsEnd + 2 + langTagCount * 4;
    if (langTagsEnd > table.length) throw new Error('truncated name format 1 langTagRecords');
    for (let i = 0; i < langTagCount; i++) {
      const off = recordsEnd + 2 + i * 4;
      const length = table.readUInt16BE(off);
      const langTagOffset = table.readUInt16BE(off + 2);
      const start = storageOffset + langTagOffset;
      if (start + length > table.length) {
        throw new Error(`langTagRecord ${i} exceeds table bounds`);
      }
      langTags.push(Buffer.from(table.subarray(start, start + length)));
    }
  }
  return { format, records, langTags };
}

function decodeNameBytes(platformID, rawBytes, nameID) {
  if (platformID === 0 || platformID === 3) {
    if (rawBytes.length % 2 !== 0) {
      throw new Error(`odd-length UTF-16BE string for platformID=${platformID} nameID=${nameID}`);
    }
    return UTF16BE.decode(rawBytes);
  }
  if (platformID === 1) {
    return rawBytes.toString('latin1');
  }
  throw new Error(`unsupported name platformID=${platformID} for nameID=${nameID}`);
}

function encodeUTF16BE(str) {
  const out = Buffer.alloc(str.length * 2);
  for (let i = 0; i < str.length; i++) {
    out.writeUInt16BE(str.charCodeAt(i), i * 2);
  }
  return out;
}

function encodeNameBytes(platformID, str, nameID) {
  if (platformID === 0 || platformID === 3) {
    return encodeUTF16BE(str);
  }
  if (platformID === 1) {
    for (let i = 0; i < str.length; i++) {
      if (str.charCodeAt(i) > 0xff) {
        throw new Error(`non-Latin1 character in platformID=1 nameID=${nameID}`);
      }
    }
    return Buffer.from(str, 'latin1');
  }
  throw new Error(`unsupported name platformID=${platformID} for nameID=${nameID}`);
}

function rewriteFontName(str, nameID) {
  if (nameID === 6 || nameID === 25) {
    return str
      .replace(/Moralerspace\s*Neon\s*HW/gi, 'IwatoMono')
      .replace(/Moralerspace/gi, 'IwatoMono');
  }
  return str
    .replace(/Moralerspace Neon HW/gi, 'Iwato Mono')
    .replace(/MoralerspaceNeonHW/gi, 'IwatoMono')
    .replace(/Moralerspace/gi, 'IwatoMono');
}

function buildNameTable({ format, records, langTags }) {
  const sorted = [...records].sort((a, b) =>
    a.platformID - b.platformID ||
    a.encodingID - b.encodingID ||
    a.languageID - b.languageID ||
    a.nameID - b.nameID
  );
  const storageChunks = [];
  const storageOffsets = new Map();
  let storageLength = 0;
  const intern = (bytes) => {
    const key = bytes.toString('hex');
    let off = storageOffsets.get(key);
    if (off === undefined) {
      off = storageLength;
      if (off > 0xffff || bytes.length > 0xffff) {
        throw new Error('name table string storage exceeds 64 KiB');
      }
      storageOffsets.set(key, off);
      storageChunks.push(bytes);
      storageLength += bytes.length;
    }
    return off;
  };
  const recordOffsets = sorted.map((rec) => intern(rec.rawBytes));
  const langTagOffsets = format === 1 ? langTags.map((bytes) => intern(bytes)) : [];
  const storageOffset = 6 + sorted.length * 12 + (format === 1 ? 2 + langTags.length * 4 : 0);
  if (storageOffset > 0xffff) {
    throw new Error('name table storageOffset exceeds 64 KiB');
  }
  const out = Buffer.alloc(storageOffset + storageLength);
  out.writeUInt16BE(format, 0);
  out.writeUInt16BE(sorted.length, 2);
  out.writeUInt16BE(storageOffset, 4);
  for (let i = 0; i < sorted.length; i++) {
    const rec = sorted[i];
    const off = 6 + i * 12;
    out.writeUInt16BE(rec.platformID, off);
    out.writeUInt16BE(rec.encodingID, off + 2);
    out.writeUInt16BE(rec.languageID, off + 4);
    out.writeUInt16BE(rec.nameID, off + 6);
    out.writeUInt16BE(rec.rawBytes.length, off + 8);
    out.writeUInt16BE(recordOffsets[i], off + 10);
  }
  if (format === 1) {
    const base = 6 + sorted.length * 12;
    out.writeUInt16BE(langTags.length, base);
    for (let i = 0; i < langTags.length; i++) {
      const off = base + 2 + i * 4;
      out.writeUInt16BE(langTags[i].length, off);
      out.writeUInt16BE(langTagOffsets[i], off + 2);
    }
  }
  let pos = storageOffset;
  for (const chunk of storageChunks) {
    chunk.copy(out, pos);
    pos += chunk.length;
  }
  return out;
}

// Rewrites OpenType naming records so the Modified Version carries no
// Reserved Font Name ("Moralerspace") while preserving copyright/license
// metadata and valid SFNT checksums.
export function renameFont(ttfBuf) {
  const { sfntVersion, tables } = parseSFNT(ttfBuf);
  if (!tables.some((t) => t.tag === 'head')) throw new Error('missing head table');
  const parsedName = parseNameTable(ttfBuf);
  const rewrittenRecords = parsedName.records.map((rec) => {
    if (PRESERVED_METADATA_NAME_IDS.has(rec.nameID)) return rec;
    const decoded = decodeNameBytes(rec.platformID, rec.rawBytes, rec.nameID);
    const rewritten = rewriteFontName(decoded, rec.nameID);
    if (rewritten === decoded) return rec;
    return {
      ...rec,
      rawBytes: encodeNameBytes(rec.platformID, rewritten, rec.nameID),
    };
  });
  const newNameTable = buildNameTable({
    format: parsedName.format,
    records: rewrittenRecords,
    langTags: parsedName.langTags,
  });

  const outTables = tables
    .map((t) => {
      if (t.tag === 'name') return { tag: t.tag, data: newNameTable };
      if (t.tag === 'head') {
        if (t.length < 12) throw new Error('truncated head table');
        const head = Buffer.from(ttfBuf.subarray(t.offset, t.offset + t.length));
        head.writeUInt32BE(0, 8);
        return { tag: t.tag, data: head };
      }
      return { tag: t.tag, data: ttfBuf.subarray(t.offset, t.offset + t.length) };
    })
    .sort((a, b) => (a.tag < b.tag ? -1 : a.tag > b.tag ? 1 : 0));

  const headerSize = 12 + outTables.length * 16;
  let cursor = headerSize;
  const layout = outTables.map((t) => {
    const offset = cursor;
    const paddedLength = (t.data.length + 3) & ~3;
    cursor += paddedLength;
    return { ...t, offset, checkSum: calcTableChecksum(t.data, 0, t.data.length) };
  });

  const out = Buffer.alloc(cursor);
  const entrySelector = Math.floor(Math.log2(layout.length));
  const searchRange = (1 << entrySelector) * 16;
  const rangeShift = layout.length * 16 - searchRange;
  out.writeUInt32BE(sfntVersion, 0);
  out.writeUInt16BE(layout.length, 4);
  out.writeUInt16BE(searchRange, 6);
  out.writeUInt16BE(entrySelector, 8);
  out.writeUInt16BE(rangeShift, 10);

  let headOffset = -1;
  for (let i = 0; i < layout.length; i++) {
    const t = layout[i];
    const dirOff = 12 + i * 16;
    out.write(t.tag, dirOff, 4, 'ascii');
    out.writeUInt32BE(t.checkSum, dirOff + 4);
    out.writeUInt32BE(t.offset, dirOff + 8);
    out.writeUInt32BE(t.data.length, dirOff + 12);
    t.data.copy(out, t.offset);
    if (t.tag === 'head') headOffset = t.offset;
  }
  const wholeSum = calcTableChecksum(out, 0, out.length);
  out.writeUInt32BE((0xb1b0afba - wholeSum) >>> 0, headOffset + 8);
  return out;
}

export function verifyNameTable(sfntBuf, label, { checkWholeChecksum = false } = {}) {
  if (checkWholeChecksum) {
    const wholeSum = calcTableChecksum(sfntBuf, 0, sfntBuf.length);
    if (wholeSum !== 0xb1b0afba) {
      throw new Error(`${label}: invalid SFNT checkSumAdjustment (wholeSum=0x${wholeSum.toString(16)})`);
    }
  }
  const { records } = parseNameTable(sfntBuf);
  let sawFamily = false;
  let sawUniqueId = false;
  let sawFullName = false;
  let sawPostScript = false;
  let sawCopyright = false;
  let sawLicense = false;
  let sawLicenseUrl = false;
  for (const rec of records) {
    if (rec.platformID !== 0 && rec.platformID !== 1 && rec.platformID !== 3) {
      if (!PRESERVED_METADATA_NAME_IDS.has(rec.nameID)) {
        throw new Error(`${label}: unsupported platformID=${rec.platformID} for nameID=${rec.nameID}`);
      }
      continue;
    }
    const str = decodeNameBytes(rec.platformID, rec.rawBytes, rec.nameID);
    if (!PRESERVED_METADATA_NAME_IDS.has(rec.nameID) || rec.nameID === 5) {
      if (/moralerspace/i.test(str)) {
        throw new Error(`${label}: Reserved Font Name leaked in nameID=${rec.nameID} (p=${rec.platformID}): ${JSON.stringify(str)}`);
      }
    }
    if (rec.nameID === 1) {
      if (str !== 'Iwato Mono') {
        throw new Error(`${label}: unexpected family nameID=1: ${JSON.stringify(str)}`);
      }
      sawFamily = true;
    } else if (rec.nameID === 3) {
      if (!str.includes('Iwato Mono')) {
        throw new Error(`${label}: unexpected unique ID nameID=3: ${JSON.stringify(str)}`);
      }
      sawUniqueId = true;
    } else if (rec.nameID === 4) {
      if (!str.startsWith('Iwato Mono')) {
        throw new Error(`${label}: unexpected full nameID=4: ${JSON.stringify(str)}`);
      }
      sawFullName = true;
    } else if (rec.nameID === 6) {
      if (!/^IwatoMono-[A-Za-z0-9]+$/.test(str)) {
        throw new Error(`${label}: unexpected PostScript nameID=6: ${JSON.stringify(str)}`);
      }
      sawPostScript = true;
    } else if (rec.nameID === 0) {
      if (/Yuko Otawara/i.test(str)) sawCopyright = true;
    } else if (rec.nameID === 13) {
      if (/SIL Open Font License/i.test(str)) sawLicense = true;
    } else if (rec.nameID === 14) {
      if (/scripts\.sil\.org\/OFL/i.test(str)) sawLicenseUrl = true;
    }
  }
  if (!sawFamily || !sawUniqueId || !sawFullName || !sawPostScript) {
    throw new Error(`${label}: missing expected renamed records (1=${sawFamily}, 3=${sawUniqueId}, 4=${sawFullName}, 6=${sawPostScript})`);
  }
  if (!sawCopyright || !sawLicense || !sawLicenseUrl) {
    throw new Error(`${label}: missing preserved OFL-1.1 metadata (0=${sawCopyright}, 13=${sawLicense}, 14=${sawLicenseUrl})`);
  }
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
  for (const family of ['Iwato Mono', 'Iwato Term']) {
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
    const rawTtf = fs.readFileSync(ttfPath);
    const ttf = renameFont(rawTtf);
    verifyNameTable(ttf, `${weight}.ttf`, { checkWholeChecksum: true });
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
      const woff2 = await subsetFont(ttf, text, {
        targetFormat: 'woff2',
        preserveNameIds: PRESERVE_SUBSET_NAME_IDS,
      });
      if (woff2.length < 4 || woff2.toString('ascii', 0, 4) !== 'wOF2') {
        throw new Error(`invalid woff2 output for ${weight}-${name}`);
      }
      const roundTripped = await fontverter.convert(woff2, 'truetype');
      verifyNameTable(roundTripped, `${PREFIX}-${weight}-${name}.woff2`);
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

function isMain() {
  if (!process.argv[1]) return false;
  try {
    return fs.realpathSync(fileURLToPath(import.meta.url)) === fs.realpathSync(process.argv[1]);
  } catch {
    return false;
  }
}

if (isMain()) {
  main().catch((err) => {
    console.error(err);
    process.exit(1);
  });
}
