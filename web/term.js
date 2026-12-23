/* Iwato's terminal. The session's terminal (internal/screen) is the only
   copy of its state; this draws what internal/termsync sends: the screen as
   rows of cells, the history as lines it fetches when they come into view.
   Nothing here parses terminal output. Text only ever goes to textContent. */
(function () {
  'use strict';
  // The UI's strings (web/i18n.js); the key itself where it is not loaded.
  const t = (key, params) => window.IwatoI18n ? window.IwatoI18n.t(key, params) : key;

  const OP = { RESET: 1, STYLE: 2, LINK: 3, RESIZE: 4, ALT: 5, SCROLL: 6, HISTFIRST: 7, ROW: 8, PATCH: 9, CURSOR: 10, MODES: 11, TITLE: 12, BELL: 13, CLIPBOARD: 14, OPEN: 15, LINES: 16, PLACE: 17, IMGROW: 18, HISTIMG: 19, UNPLACE: 20, HISTCUT: 21, MOVEROWS: 22, SESSION: 23 };
  const KIND = { hello: 0x76, input: 0x64, resize: 0x72, ack: 0x61, history: 0x67, image: 0x69, frame: 0x46, page: 0x50, ping: 0x70, pong: 0x51, imageData: 0x49 };
  const MAX_IMAGE = 64 << 20; // bytes of one image the page takes
  const MAX_ASKED = 256; // images asked for and not come yet (the server takes 1024)
  const PAGE = 200; // history lines per request
  const MAX_LINES = 5000; // history lines kept in the page; older ones are fetched again
  const decoder = new TextDecoder('utf-8');
  const encoder = new TextEncoder();
  const FLAG = { bold: 1, dim: 2, italic: 4, blink: 8, inverse: 16, hidden: 32, strike: 64, overline: 128 };

  function uvarints(...values) {
    const out = [];
    for (let v of values) {
      if (typeof v === 'bigint') {
        while (v >= 0x80n) { out.push(Number(v & 0x7fn) | 0x80); v >>= 7n; }
        out.push(Number(v));
        continue;
      }
      while (v >= 0x80) { out.push((v % 128) | 0x80); v = Math.floor(v / 128); }
      out.push(v);
    }
    return out;
  }

  // A message for the server: its kind byte, then the payload.
  function message(kind, payload) {
    const out = new Uint8Array(1 + payload.length);
    out[0] = kind;
    out.set(payload, 1);
    return out;
  }

  class Reader {
    constructor(bytes) { this.b = bytes; this.i = 0; }
    get done() { return this.i >= this.b.length; }
    u() {
      let v = 0;
      let m = 1;
      for (;;) {
        if (this.i >= this.b.length) throw new Error('short message');
        const c = this.b[this.i++];
        v += (c & 0x7f) * m;
        if (c < 0x80) return v;
        m *= 128;
      }
    }
    u64() {
      let v = 0n;
      let shift = 0n;
      for (;;) {
        if (this.i >= this.b.length) throw new Error('short message');
        const c = this.b[this.i++];
        if (shift > 63n || (shift === 63n && c > 1)) throw new Error('uvarint overflow');
        v |= BigInt(c & 0x7f) << shift;
        if (c < 0x80) return v;
        shift += 7n;
      }
    }
    byte() {
      if (this.i >= this.b.length) throw new Error('short message');
      return this.b[this.i++];
    }
    bytes() {
      const n = this.u();
      if (this.i + n > this.b.length) throw new Error('short message');
      const s = this.b.subarray(this.i, this.i + n);
      this.i += n;
      return s;
    }
    str() { return decoder.decode(this.bytes()); }
  }

  // A row's cells from screen.AppendRow's encoding: {t, w, s}; a wide cell
  // is followed by its right half {t: '', w: 0}.
  function decodeCells(bytes) {
    const r = new Reader(bytes);
    const cells = [];
    while (!r.done) {
      const s = r.u();
      const kind = r.byte();
      const text = decoder.decode(r.bytes());
      const w = kind & 3;
      const push = (t) => {
        cells.push({ t, w, s });
        if (w === 2) cells.push({ t: '', w: 0, s });
      };
      if (kind & 4) push(text);
      else for (const ch of text) push(ch);
    }
    return cells;
  }

  // The fragments of images over a row: {p: placement, y: its row}.
  function readFrags(r) {
    const out = [];
    for (let n = r.u(); n > 0; n--) out.push({ p: r.u(), y: r.u() });
    return out;
  }

  const blankCell = () => ({ t: ' ', w: 1, s: 0 });
  const blankCells = (n) => Array.from({ length: n }, blankCell);

  // Units of Chrome's layout (1/64 device pixel) per CSS pixel. A length
  // measured is a float a hair off the layout's (one a hair short loses a
  // whole unit): in units, a row's height and what is counted in rows are
  // exact.
  const layoutUnit = () => 64 * (window.devicePixelRatio || 1);

  // Emoji_Presentation (internal/screen/width.go's emojiPresentation), as lo, hi pairs.
  const emojiPresentation = [0x231a,0x231b,0x23e9,0x23ec,0x23f0,0x23f0,0x23f3,0x23f3,0x25fd,0x25fe,0x2614,0x2615,0x2648,0x2653,0x267f,0x267f,0x2693,0x2693,0x26a1,0x26a1,0x26aa,0x26ab,0x26bd,0x26be,0x26c4,0x26c5,0x26ce,0x26ce,0x26d4,0x26d4,0x26ea,0x26ea,0x26f2,0x26f3,0x26f5,0x26f5,0x26fa,0x26fa,0x26fd,0x26fd,0x2705,0x2705,0x270a,0x270b,0x2728,0x2728,0x274c,0x274c,0x274e,0x274e,0x2753,0x2755,0x2757,0x2757,0x2795,0x2797,0x27b0,0x27b0,0x27bf,0x27bf,0x2b1b,0x2b1c,0x2b50,0x2b50,0x2b55,0x2b55,0x1f004,0x1f004,0x1f0cf,0x1f0cf,0x1f18e,0x1f18e,0x1f191,0x1f19a,0x1f201,0x1f201,0x1f21a,0x1f21a,0x1f22f,0x1f22f,0x1f232,0x1f236,0x1f238,0x1f23a,0x1f250,0x1f251,0x1f300,0x1f320,0x1f32d,0x1f335,0x1f337,0x1f37c,0x1f37e,0x1f393,0x1f3a0,0x1f3ca,0x1f3cf,0x1f3d3,0x1f3e0,0x1f3f0,0x1f3f4,0x1f3f4,0x1f3f8,0x1f43e,0x1f440,0x1f440,0x1f442,0x1f4fc,0x1f4ff,0x1f53d,0x1f54b,0x1f54e,0x1f550,0x1f567,0x1f57a,0x1f57a,0x1f595,0x1f596,0x1f5a4,0x1f5a4,0x1f5fb,0x1f64f,0x1f680,0x1f6c5,0x1f6cc,0x1f6cc,0x1f6d0,0x1f6d2,0x1f6d5,0x1f6d7,0x1f6dc,0x1f6df,0x1f6eb,0x1f6ec,0x1f6f4,0x1f6fc,0x1f7e0,0x1f7eb,0x1f7f0,0x1f7f0,0x1f90c,0x1f93a,0x1f93c,0x1f945,0x1f947,0x1f9ff,0x1fa70,0x1fa7c,0x1fa80,0x1fa89,0x1fa8f,0x1fac6,0x1face,0x1fadc,0x1fadf,0x1fae9,0x1faf0,0x1faf8];
  // The cells a character takes: 0 for a combining mark, 2 for East Asian wide,
  // fullwidth and emoji, else 1. The server decides this for what it prints; only the
  // text an IME is composing, which the page draws itself, needs it here.
  const cellsOf = (t) => {
    const c = t.codePointAt(0);
    for (let i = 0; i < emojiPresentation.length; i += 2) if (c >= emojiPresentation[i] && c <= emojiPresentation[i + 1]) return 2;
    if ((c >= 0x300 && c <= 0x36f) || c === 0x200d || (c >= 0xfe00 && c <= 0xfe0f)) return 0;
    if ((c >= 0x1100 && c <= 0x115f) || (c >= 0x2e80 && c <= 0x303e) || (c >= 0x3041 && c <= 0x33ff) ||
      (c >= 0x3400 && c <= 0x4dbf) || (c >= 0x4e00 && c <= 0x9fff) || (c >= 0xa000 && c <= 0xa4cf) ||
      (c >= 0xac00 && c <= 0xd7a3) || (c >= 0xf900 && c <= 0xfaff) || (c >= 0xfe30 && c <= 0xfe6f) ||
      (c >= 0xff00 && c <= 0xff60) || (c >= 0xffe0 && c <= 0xffe6) || (c >= 0x1f300 && c <= 0x1f64f) ||
      (c >= 0x1f900 && c <= 0x1f9ff) || (c >= 0x20000 && c <= 0x3fffd)) return 2;
    return 1;
  };

  // Lays the composing text out as a terminal would print it from the cursor
  // (col, row): a character that does not fit in the row starts the next one
  // at column 0. The lines are shifted up when the last would fall below the
  // screen.
  function preeditLayout(text, col, row, cols, rows) {
    const lines = [{ row, col, chars: [] }];
    let x = col;
    for (const t of Array.from(text)) {
      const w = cellsOf(t);
      if (w === 0) {
        const last = lines[lines.length - 1].chars.at(-1);
        if (last) last.t += t;
        continue;
      }
      if (x > 0 && x + w > cols) {
        lines.push({ row: lines[lines.length - 1].row + 1, col: 0, chars: [] });
        x = 0;
      }
      lines[lines.length - 1].chars.push({ t, w });
      x += w;
    }
    const over = lines[lines.length - 1].row - (rows - 1);
    if (over > 0) for (const l of lines) l.row = Math.max(0, l.row - over);
    return lines.filter((l) => l.chars.length);
  }

  // Block elements (▀▐▛█▜▌, Claude Code's logo) are painted to fill the
  // cell instead of drawn with the font, whose glyphs do not meet across
  // cells and rows. Each is one mask of rectangles [x0, y0, x1, y1] in
  // eighths of the cell, drawn a little past the cell (styles.css) so that
  // neighbours overlap instead of leaving a hairline at fractional pixels.
  const blockShapes = (() => {
    const m = new Map();
    const UL = [0, 0, 4, 4], UR = [4, 0, 8, 4], LL = [0, 4, 4, 8], LR = [4, 4, 8, 8];
    m.set(0x2580, [[0, 0, 8, 4]]);
    for (let n = 1; n <= 8; n++) m.set(0x2580 + n, [[0, 8 - n, 8, 8]]);
    for (let n = 7; n >= 1; n--) m.set(0x2588 + 8 - n, [[0, 0, n, 8]]);
    m.set(0x2590, [[4, 0, 8, 8]]);
    m.set(0x2594, [[0, 0, 8, 1]]);
    m.set(0x2595, [[7, 0, 8, 8]]);
    [[LL], [LR], [UL], [UL, LL, LR], [UL, LR], [UL, UR, LL], [UL, UR, LR], [UR], [UR, LL], [UR, LL, LR]]
      .forEach((r, i) => m.set(0x2596 + i, r));
    // Shades: the whole cell, lighter.
    [[0x2591, .25], [0x2592, .5], [0x2593, .75]].forEach(([code, o]) => m.set(code, Object.assign([[0, 0, 8, 8]], { o })));
    const css = new Map();
    for (const [code, v] of m) {
      const path = v.map(([x0, y0, x1, y1]) => `M${x0} ${y0}H${x1}V${y1}H${x0}Z`).join('');
      const svg = `<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 8 8' preserveAspectRatio='none' shape-rendering='crispEdges'><path d='${path}'${v.o ? ` fill-opacity='${v.o}'` : ''}/></svg>`;
      css.set(code, `--iw-blk:url("data:image/svg+xml,${encodeURIComponent(svg)}")`);
    }
    return css;
  })();

  // Iwato Term (Iwato Mono, derived from Moralerspace Neon HW) draws these 1-cell symbols at narrow
  // half-width (adv=525) or full-width (adv=1050); CSS scales them under .iw-hw.
  function smallHWSymbol(c) {
    return (c >= 0x2460 && c <= 0x2468) || (c >= 0x2190 && c <= 0x2193) ||
      c === 0x21d2 || c === 0x21d4 ||
      c === 0x25a0 || c === 0x25a1 || c === 0x25b2 || c === 0x25b3 ||
      c === 0x25bc || c === 0x25bd || c === 0x25c6 || c === 0x25c7 ||
      c === 0x25cb || c === 0x25ce || c === 0x25cf ||
      c === 0x2605 || c === 0x2606 || c === 0x266a;
  }
  function wideHWSymbol(c) {
    return (c >= 0x2469 && c <= 0x2473) || c === 0x203b;
  }
  function hwSymbol(c) { return smallHWSymbol(c) || wideHWSymbol(c); }

  // A wrapped continuation segment sits directly after the previous segment in
  // the same .iw-line, so a trailing symbol cannot overflow across the boundary.
  function tightenSegEnd(seg) {
    const last = seg?.lastChild;
    if (!last || last.nodeType !== 1) return;
    if (last.classList.contains('iw-sym-w')) { last.classList.remove('iw-sym-w'); last.classList.add('iw-sym-t'); }
    else if (last.classList.contains('iw-sym-fw')) { last.classList.remove('iw-sym-fw'); last.classList.add('iw-sym-f'); }
  }

  let instances = 0;

  class IwatoTerminal {
    // options: theme, fontFamily, fontSize, and callbacks
    // send(bytes) for protocol messages, input(text) for the program
    // (typed text goes through mapInput(text) first), onLink(url, event),
    // openable(path link): whether it opens (a boolean or its promise),
    // onClipboard(text), onOpen(url), onBell(), onTitle(text), onCursor(),
    // onFiles(files) for files pasted without text or dropped.
    constructor(host, options) {
      this.options = options;
      this.id = ++instances;
      this.cols = 0;
      this.rows = 0;
      this.modes = { appCursor: false, appKeypad: false, bracketedPaste: false, focus: false, colorScheme: false, noAltScroll: false, mouse: 0, encoding: 0 };
      this.cursor = { x: 0, y: 0, hidden: false, blink: true, shape: 0 };
      this.styles = new Map();
      this.links = new Map();
      // Images (kitty's graphics protocol): placements by id, images by
      // key ({url} once fetched), and OpHistImg's fragments until the lines
      // they are for come.
      this.places = new Map();
      this.images = new Map();
      this.histImg = new Map();
      this.asked = 0; // images asked for and not come yet
      this.toAsk = []; // and those waiting to be asked for
      this.grid = [];
      this.dirty = new Set();
      this.rowsReordered = false; // rowEls reordered; synced to .iw-screen in render()
      this.hotDropped = false;
      this.urlLines = new Set(); // history segments drawn since the last render
      this.alt = false;
      this.hist = { first: 0, next: 0, from: 0, requested: -1, segs: new Map(), gaps: 0 };
      this.frame = null;
      this.ackDue = 0;
      this.sessionToken = 0n;
      this.lastSeq = 0;
      this.ackedSeq = 0;
      this.composing = false;
      this.focused = false;
      this.visible = true;
      this.live = true;

      this.root = document.createElement('div');
      this.root.className = 'iw-term iw-t' + this.id;
      this.root.tabIndex = -1;
      this.more = document.createElement('div');
      this.more.className = 'iw-more';
      this.more.hidden = true;
      this.histEl = document.createElement('div');
      this.histEl.className = 'iw-hist';
      this.screen = document.createElement('div');
      this.screen.className = 'iw-screen';
      this.cursorEl = document.createElement('div');
      this.cursorEl.className = 'iw-cursor';
      this.input = document.createElement('textarea');
      this.input.className = 'iw-input';
      this.input.setAttribute('aria-label', t('term.input'));
      this.input.autocapitalize = 'off';
      this.input.autocomplete = 'off';
      this.input.spellcheck = false;
      this.input.setAttribute('autocorrect', 'off');
      window.IwatoAutofill?.mark(this.input);
      // The text being composed (IME), drawn at the cursor. The input
      // itself stays invisible: it may still hold committed text.
      this.preedit = document.createElement('div');
      this.preedit.className = 'iw-preedit';
      this.preedit.hidden = true;
      this.hintEl = document.createElement('div');
      this.hintEl.className = 'iw-hint';
      this.screen.append(this.cursorEl, this.input, this.preedit, this.hintEl);
      this.root.append(this.more, this.histEl, this.screen);
      this.styleSheet = document.createElement('style');
      this.root.append(this.styleSheet);
      // The selection, painted the height of whole rows (the browser's own
      // only covers the glyphs and leaves a line between rows).
      this.selEl = document.createElement('div');
      this.selEl.className = 'iw-sel';
      this.root.append(this.selEl);
      this.onSelection = () => this.drawSelection();
      document.addEventListener('selectionchange', this.onSelection);
      this.onVisibility = () => this.schedule();
      document.addEventListener('visibilitychange', this.onVisibility);
      host.append(this.root);
      this.stick = true;
      this.stuckTop = 0;
      this.lastTop = 0;
      this.lastMax = 0;
      this.measure();
      this.attachInput();
      this.attachPointer();
      this.root.addEventListener('scroll', () => {
        // Scroll events come later: the one for keeping to the bottom may
        // arrive after more lines came in, and must not read as the owner
        // scrolling up.
        const top = this.root.scrollTop;
        if (this.stick && top === this.stuckTop) { this.maybeFetch(); return; }
        // Any move up lets go, however small (a touchpad's first pixels):
        // within the slack the next frame would pull it back down. A move up
        // while the content got shorter is the browser keeping in range.
        const max = this.root.scrollHeight - this.root.clientHeight;
        if (top < this.lastTop && max >= this.lastMax) this.stick = false;
        else if (top >= max - 4) this.stick = true;
        this.lastTop = top;
        this.lastMax = max;
        this.maybeFetch();
      }, { passive: true });
    }

    // ------------------------------------------------------------ layout

    // Measures the cell from the font as it renders now. A row is the font's
    // height (its ascent and descent, as the browser rounds them to device
    // pixels), the box an inline background covers: colored rows then meet
    // with no line or overlap between them at any scale. A terminal not laid
    // out (display:none) measures nothing and keeps its cell until fit runs
    // again once shown (a guess of 0.6em is wider than the font's half-width
    // glyphs and spreads boxed characters, the cursor and the composing
    // text apart). Returns whether the cell changed.
    measure() {
      const o = this.options;
      this.root.classList.toggle('iw-hw', /\bIwato Term\b/.test(o.fontFamily || ''));
      // An inline box: a span placed absolutely is a block, as tall as its line.
      const probe = document.createElement('div');
      probe.style.cssText = 'position:absolute;visibility:hidden;white-space:pre;font-family:' + o.fontFamily + ';font-size:' + o.fontSize + 'px';
      const text = probe.appendChild(document.createElement('span'));
      text.textContent = 'W'.repeat(100);
      this.root.append(probe);
      const box = text.getBoundingClientRect();
      probe.remove();
      const unit = layoutUnit();
      const cellW = box.width > 0 ? box.width / 100 : this.cellW || o.fontSize * 0.6;
      const cellH = box.height > 0 ? Math.round(box.height * unit) / unit : this.cellH || o.fontSize * 1.25;
      const s = this.root.style;
      s.fontFamily = o.fontFamily;
      s.fontSize = o.fontSize + 'px';
      s.color = o.theme.foreground;
      s.background = o.theme.background;
      if (cellW === this.cellW && cellH === this.cellH) return false;
      this.cellW = cellW;
      this.cellH = cellH;
      s.setProperty('--iw-cw', cellW + 'px');
      s.setProperty('--iw-ch', cellH + 'px');
      return true;
    }

    // Measures again and moves what is placed in pixels (the rows' boxes
    // follow the CSS variables by themselves).
    remeasure() {
      if (!this.measure()) return false;
      this.screen.style.width = this.cols * this.cellW + 'px';
      this.placeCursor();
      this.drawSelection();
      return true;
    }

    setFont(family) {
      this.options.fontFamily = family;
      this.remeasure();
    }

    // The size that fits the host.
    fit() {
      this.remeasure();
      this.schedule();
      const width = this.root.clientWidth;
      // Not clientHeight, which rounds: a screen half a pixel taller than
      // the view leaves no whole-pixel scroll position at its bottom.
      const unit = layoutUnit();
      const height = Math.round(this.root.getBoundingClientRect().height * unit);
      const row = Math.round(this.cellH * unit);
      // The pixels short of a row go below the screen, as other terminals
      // leave them: above it, they would show a slice of the history.
      this.screen.style.paddingBottom = height % row / unit + 'px';
      return { cols: Math.max(2, Math.floor(width / this.cellW)), rows: Math.max(2, Math.floor(height / row)) };
    }

    // ------------------------------------------------------------ messages

    // Drops the saved resume token so the next hello attaches fresh (used when
    // switching to a different terminal session or restarting one).
    clearResume() {
      this.sessionToken = 0n;
      this.lastSeq = 0;
      this.ackedSeq = 0;
    }

    // The hello carries the size to attach at; without one (a terminal
    // that is not laid out, whose fit would be 2×2) it says 0×0 and the
    // session keeps its size. When this terminal holds a fully-acked session
    // token, it appends (token, ackedSeq) so the server can resume with a diff.
    hello(size) {
      const { cols, rows } = size || { cols: 0, rows: 0 };
      const resume = this.sessionToken && this.ackedSeq > 0 && this.ackedSeq === this.lastSeq;
      // Pending acks and in-flight requests belonged to the previous socket.
      this.ackDue = 0;
      if (this.hist) this.hist.requested = -1;
      this.asked = 0;
      this.toAsk = [];
      if (this.images) {
        for (const [key, im] of this.images) {
          if (im.url === null) { im.buf = null; im.got = 0; this.toAsk.push(key); }
        }
      }
      if (resume) {
        const px = cols ? this.pixels(cols, rows) : [0, 0];
        return message(KIND.hello, uvarints(1, cols, rows, ...px, this.sessionToken, this.ackedSeq));
      }
      return message(KIND.hello, uvarints(1, cols, rows, ...(cols ? this.pixels(cols, rows) : [])));
    }

    resizeMessage(cols, rows) { return message(KIND.resize, uvarints(cols, rows, ...this.pixels(cols, rows))); }

    // The screen's size in device pixels, which programs that draw images
    // size them by (an image then shows at its own resolution).
    pixels(cols, rows) {
      const ratio = window.devicePixelRatio || 1;
      return [Math.min(65535, Math.round(cols * this.cellW * ratio)), Math.min(65535, Math.round(rows * this.cellH * ratio))];
    }

    // Takes one message from the server (its kind byte and payload).
    receive(bytes) {
      const kind = bytes[0];
      const r = new Reader(bytes.subarray(1));
      if (kind === KIND.frame) {
        const seq = r.u();
        try {
          this.apply(r);
        } catch (e) {
          this.clearResume();
          throw e;
        }
        this.lastSeq = seq;
        this.ackDue = seq;
        if (this.toAsk.length) this.askImages();
      } else if (kind === KIND.page) {
        this.apply(r);
      } else if (kind === KIND.imageData) {
        this.imagePiece(r);
        return;
      }
      if (this.drawn()) this.schedule();
      else if (this.live) this.ack();
    }

    // Whether the terminal is shown (the page tells it: the sandbox and the
    // tab shown), and whether its model is wanted (live: its sandbox is the
    // selected one, whose other tabs read the model). Hidden, it draws only
    // once shown; it acknowledges frames only while live, so termsync stops
    // sending them to other sandboxes' terminals until they are selected.
    setVisible(on, live = on) {
      this.visible = on;
      this.live = live;
      if (live) this.ack();
      this.schedule();
    }

    drawn() { return this.visible && !document.hidden; }

    ack() {
      if (!this.ackDue) return;
      const seq = this.ackDue;
      this.ackDue = 0;
      this.ackedSeq = seq;
      this.options.send(message(KIND.ack, uvarints(seq)));
    }

    apply(r) {
      while (!r.done) {
        const op = r.byte();
        switch (op) {
          case OP.RESET: {
            this.sessionToken = 0n;
            this.cols = r.u(); this.rows = r.u();
            this.setAlt(r.u() === 1);
            this.styles.clear(); this.links.clear();
            this.places.clear(); this.histImg.clear();
            for (const im of this.images.values()) if (im.url) URL.revokeObjectURL(im.url);
            this.images.clear();
            this.asked = 0; this.toAsk = [];
            for (const sheet = this.styleSheet.sheet; sheet.cssRules.length;) sheet.deleteRule(sheet.cssRules.length - 1);
            this.hist.first = r.u(); this.hist.next = r.u();
            this.clearHistory();
            this.hist.requested = -1;
            this.blankGrid();
            break;
          }
          case OP.SESSION: this.sessionToken = r.u64(); break;
          case OP.STYLE: {
            const id = r.u();
            const st = { fg: r.u(), bg: r.u(), ul: r.u(), flags: r.u(), underline: r.u(), link: r.u() };
            this.styles.set(id, st);
            this.defineStyle(id, st);
            break;
          }
          case OP.LINK: { const id = r.u(); this.links.set(id, r.str()); break; }
          case OP.RESIZE: this.cols = r.u(); this.rows = r.u(); this.blankGrid(); break;
          case OP.ALT: this.setAlt(r.byte() === 1); this.blankGrid(); break;
          case OP.SCROLL: this.scroll(r); break;
          case OP.HISTFIRST: this.dropBefore(r.u()); break;
          case OP.HISTCUT: this.cutHistory(r.u()); break;
          case OP.MOVEROWS: this.moveRows(r.u(), r.u(), r.u()); break;
          case OP.ROW: {
            const y = r.u(); const cont = r.u() === 1; const cells = decodeCells(r.bytes());
            while (cells.length < this.cols) cells.push(blankCell());
            this.grid[y] = { cells: cells.slice(0, this.cols), cont };
            this.dirty.add(y);
            break;
          }
          case OP.PATCH: {
            const y = r.u(); const x = r.u(); const cells = decodeCells(r.bytes());
            const row = this.grid[y];
            for (let i = 0; i < cells.length && x + i < row.cells.length; i++) row.cells[x + i] = cells[i];
            this.dirty.add(y);
            break;
          }
          case OP.CURSOR: {
            this.cursor.x = r.u(); this.cursor.y = r.u();
            const flags = r.u();
            this.cursor.hidden = !!(flags & 1); this.cursor.blink = !!(flags & 2);
            this.cursor.shape = r.u();
            this.cursorMoved = true;
            break;
          }
          case OP.MODES: {
            const f = r.u();
            Object.assign(this.modes, { appCursor: !!(f & 1), appKeypad: !!(f & 2), bracketedPaste: !!(f & 4), focus: !!(f & 8), colorScheme: !!(f & 16), noAltScroll: !!(f & 32) });
            this.modes.mouse = r.u(); this.modes.encoding = r.u();
            this.root.classList.toggle('iw-mouse', this.modes.mouse !== 0);
            break;
          }
          case OP.TITLE: this.title = r.str(); this.options.onTitle?.(this.title); break;
          case OP.BELL: this.options.onBell?.(); break;
          case OP.CLIPBOARD: this.options.onClipboard?.(r.str()); break;
          case OP.OPEN: this.options.onOpen?.(r.str()); break;
          case OP.LINES: this.lines(r); break;
          case OP.PLACE: {
            const id = r.u();
            const p = { image: r.u(), imageW: r.u(), imageH: r.u(), x: r.u(), offX: r.u(), offY: r.u(), w: r.u(), h: r.u(), srcX: r.u(), srcY: r.u(), srcW: r.u(), srcH: r.u() };
            const z = r.u();
            p.z = z % 2 ? -(z + 1) / 2 : z / 2;
            this.places.set(id, p);
            break;
          }
          case OP.IMGROW: {
            const y = r.u(); const img = readFrags(r);
            if (this.grid[y]) { this.grid[y].img = img; this.dirty.add(y); }
            break;
          }
          case OP.HISTIMG: { const id = r.u(); this.histImg.set(id, readFrags(r)); break; }
          case OP.UNPLACE: for (let n = r.u(); n > 0; n--) this.places.delete(r.u()); break;
          default: throw new Error('unknown operation ' + op);
        }
      }
    }

    blankGrid() {
      this.grid = Array.from({ length: this.rows }, () => ({ cells: blankCells(this.cols), cont: false }));
      // Only the rows are replaced: moving the input would lose the focus.
      for (const el of this.rowEls || []) el.remove();
      this.rowEls = Array.from({ length: this.rows }, () => {
        const el = document.createElement('div');
        el.className = 'iw-row';
        this.screen.insertBefore(el, this.cursorEl);
        return el;
      });
      this.rowsReordered = false;
      this.dirty.clear();
      for (let y = 0; y < this.rows; y++) this.dirty.add(y);
      this.screen.style.width = this.cols * this.cellW + 'px';
    }

    setAlt(on) {
      this.alt = on;
      this.root.classList.toggle('iw-alt', on);
    }

    // ------------------------------------------------------------ history
    //
    // The history shown is lines (one .iw-line per logical line, one .iw-seg
    // per history id in it) and gaps (.iw-gap: ids not fetched yet, as tall
    // as their lines would be). Lines past the top of what is shown and
    // gaps are fetched when they come into view.

    clearHistory() {
      this.histEl.replaceChildren();
      this.hist.segs.clear();
      this.hist.gaps = 0;
      this.hist.from = this.hist.next;
      this.hist.requested = -1;
    }

    // cutHistory drops the lines from next on: a resize back gave them to
    // the screen. They are the last ones, below what a reader scrolled to.
    cutHistory(next) {
      const h = this.hist;
      for (const [id, el] of h.segs) {
        if (id < next) continue;
        const line = el.parentElement;
        el.remove();
        h.segs.delete(id);
        if (line && !line.childElementCount) line.remove();
      }
      if (h.gaps) {
        for (const gap of Array.from(this.histEl.querySelectorAll('.iw-gap'))) {
          if (Number(gap.dataset.from) >= next) {
            gap.remove();
            h.gaps--;
          } else if (Number(gap.dataset.to) > next) {
            this.setGap(gap, Number(gap.dataset.from), next);
          }
        }
      }
      h.next = next;
      h.from = Math.min(h.from, next);
    }

    scroll(r) {
      const n = r.u();
      const m = r.u();
      const h = this.hist;
      const known = this.alt ? 0 : Math.min(n, this.rows);
      for (let i = 0; i < known; i++) {
        const img = this.histImg.has(h.next + i) ? this.histImg.get(h.next + i) : this.grid[i].img;
        this.appendLine(h.next + i, this.grid[i].cont, this.grid[i].cells, img);
      }
      this.histImg.clear();
      if (n > known) this.appendGap(h.next + known, h.next + n);
      for (let j = 0; j < m; j++) {
        const i = r.u(); const cont = r.byte() === 1; const cells = decodeCells(r.bytes());
        this.fillLine(h.next + i, cont, cells);
      }
      if (!this.alt) {
        this.grid.splice(0, known);
        for (let i = 0; i < known; i++) this.grid.push({ cells: blankCells(this.cols), cont: false });
        this.shiftScreen(known);
      }
      if (h.from === h.next && !this.histEl.firstElementChild) h.from = h.next + n;
      h.next += n;
      this.trimHistory();
    }

    // Shifts row references and link caches up by known rows; DOM moves happen
    // once in render() so scrolling while hidden does not touch .iw-screen.
    shiftScreen(known) {
      if (known <= 0) return;
      const moved = this.rowEls.splice(0, known);
      this.rowEls.push(...moved);
      this.rowsReordered = true;
      if (this.hotRow && moved.includes(this.hotRow)) {
        this.hotRow = this.hotGroup = null;
        this.hotDropped = true;
      }
      const nextDirty = new Set();
      for (const y of this.dirty) if (y >= known) nextDirty.add(y - known);
      for (let y = this.rows - known; y < this.rows; y++) nextDirty.add(y);
      // Preedit hides cells on this.under's rows; redraw the shifted rows so
      // .iw-hide does not move up with them.
      if (this.under?.size) {
        for (const y of this.under.keys()) {
          if (y >= known) nextDirty.add(y - known);
          nextDirty.add(y);
        }
      }
      this.dirty = nextDirty;
      if (this.screenLinks) {
        const shifted = new Map();
        for (const [y, v] of this.screenLinks) if (y >= known) shifted.set(y - known, v);
        this.screenLinks = shifted;
      }
      if (this.linkLines && this.linkLines.n === this.rows && this.linkLines.cols === this.cols && window.IwatoLinks) {
        this.linkLines = { n: this.rows, cols: this.cols, lines: window.IwatoLinks.shiftLines(this.linkLines.lines, known) };
      } else {
        this.linkLines = null;
      }
    }

    // Moves count screen rows from src to dst, recycling the overwritten row
    // elements into the vacated slots. DOM reordering is deferred to render()
    // so hidden terminals never touch .iw-screen.
    moveRows(src, dst, count) {
      if (!(count > 0 && src !== dst && src >= 0 && dst >= 0 && src <= this.rows - count && dst <= this.rows - count)) {
        throw new Error('invalid move rows');
      }
      const delta = dst - src;
      const k = Math.min(count, Math.abs(delta));
      const overStart = dst < src ? dst : dst + count - k;
      const vacStart = dst < src ? src + count - k : src;
      const movedGrid = this.grid.slice(src, src + count);
      for (let i = 0; i < count; i++) this.grid[dst + i] = movedGrid[i];
      for (let i = 0; i < k; i++) this.grid[vacStart + i] = { cells: blankCells(this.cols), cont: false };
      const movedEls = this.rowEls.slice(src, src + count);
      const overEls = this.rowEls.slice(overStart, overStart + k);
      for (let i = 0; i < count; i++) this.rowEls[dst + i] = movedEls[i];
      for (let i = 0; i < k; i++) this.rowEls[vacStart + i] = overEls[i];
      this.rowsReordered = true;
      if (this.hotRow && overEls.includes(this.hotRow)) {
        this.hotRow = this.hotGroup = null;
        this.hotDropped = true;
      }
      const nextDirty = new Set();
      for (const y of this.dirty) {
        if (y >= src && y < src + count) nextDirty.add(y + delta);
        else if (y < dst || y >= dst + count) nextDirty.add(y);
      }
      for (let i = 0; i < k; i++) nextDirty.add(vacStart + i);
      if (this.under?.size) {
        for (const y of this.under.keys()) {
          if (y >= src && y < src + count) nextDirty.add(y + delta);
          if ((y >= src && y < src + count) || (y >= dst && y < dst + count)) nextDirty.add(y);
        }
      }
      this.dirty = nextDirty;
      if (this.screenLinks) {
        const next = new Map();
        for (const [y, v] of this.screenLinks) {
          if (y >= src && y < src + count) next.set(y + delta, v);
          else if (y < dst || y >= dst + count) next.set(y, v);
        }
        this.screenLinks = next;
      }
      if (this.linkLines && this.linkLines.n === this.rows && this.linkLines.cols === this.cols && window.IwatoLinks) {
        this.linkLines = { n: this.rows, cols: this.cols, lines: window.IwatoLinks.moveLines(this.linkLines.lines, src, dst, count) };
      } else {
        this.linkLines = null;
      }
    }

    seg(id, cont, cells, img) {
      const el = document.createElement('span');
      el.className = 'iw-seg';
      el.dataset.id = String(id);
      el.dataset.cont = cont ? '1' : '';
      el.img = img;
      this.renderCells(trimCells(cells), el, false);
      this.renderImages(img, el);
      this.hist.segs.set(id, el);
      this.urlLines.add(el); // replaced by its line once placed
      return el;
    }

    // Adds history line id at the bottom (after the lines shown).
    appendLine(id, cont, cells, img) {
      const el = this.seg(id, cont, cells, img);
      const last = this.histEl.lastElementChild;
      if (cont && last && last.classList.contains('iw-line')) {
        tightenSegEnd(last.lastElementChild);
        last.append(el);
      } else {
        const line = document.createElement('div');
        line.className = 'iw-line';
        line.append(el);
        this.histEl.append(line);
      }
      if (this.histEl.childElementCount === 1) this.hist.from = id;
    }

    gapElement(from, to) {
      const gap = document.createElement('div');
      gap.className = 'iw-gap';
      this.setGap(gap, from, to);
      return gap;
    }

    setGap(gap, from, to) {
      gap.dataset.from = String(from);
      gap.dataset.to = String(to);
      gap.style.height = (to - from) * this.cellH + 'px';
    }

    appendGap(from, to) {
      const last = this.histEl.lastElementChild;
      if (last && last.classList.contains('iw-gap') && Number(last.dataset.to) === from) {
        this.setGap(last, Number(last.dataset.from), to);
      } else {
        this.histEl.append(this.gapElement(from, to));
        this.hist.gaps++;
        if (this.histEl.childElementCount === 1) this.hist.from = from;
      }
    }

    fillLine(id, cont, cells) {
      const old = this.hist.segs.get(id);
      if (!old) return;
      old.replaceChildren();
      old.dataset.cont = cont ? '1' : '';
      this.renderCells(trimCells(cells), old, false);
      if (old.nextElementSibling) tightenSegEnd(old);
      this.renderImages(old.img, old);
      this.urlLines.add(old);
    }

    // A page of history lines: into a gap, or above the lines shown.
    lines(r) {
      const first = r.u();
      const count = r.u();
      const h = this.hist;
      const items = [];
      for (let i = 0; i < count; i++) items.push({ id: first + i, cont: r.byte() === 1, cells: decodeCells(r.bytes()), img: this.histImg.get(first + i) });
      this.histImg.clear();
      h.requested = -1;
      const before = this.root.scrollHeight;
      const anchor = this.stick ? null : this.anchor();
      const above = items.filter((it) => it.id < h.from && !h.segs.has(it.id));
      if (above.length) this.histEl.prepend(this.block(above));
      if (h.gaps) {
        for (const gap of [...this.histEl.querySelectorAll(':scope > .iw-gap')]) {
          const from = Number(gap.dataset.from);
          const to = Number(gap.dataset.to);
          const inside = items.filter((it) => it.id >= from && it.id < to && !h.segs.has(it.id));
          if (!inside.length) continue;
          const a = inside[0].id;
          const b = inside[inside.length - 1].id + 1;
          const after = b < to ? this.gapElement(b, to) : null;
          const block = this.block(inside);
          const last = block.lastChild;
          gap.after(block);
          if (after) {
            last.after(after);
            h.gaps++;
          }
          if (a > from) this.setGap(gap, from, a);
          else {
            gap.remove();
            h.gaps--;
          }
        }
      }
      for (const it of items) {
        if (!h.segs.has(it.id) || above.includes(it)) continue;
        h.segs.get(it.id).img = it.img;
        this.fillLine(it.id, it.cont, it.cells);
      }
      this.recomputeFrom();
      if (anchor) this.restoreAnchor(anchor);
      else if (!this.stick) this.root.scrollTop += this.root.scrollHeight - before;
      this.updateMore();
      this.schedule();
    }

    // Lines for a page, as a fragment.
    block(items) {
      const frag = document.createDocumentFragment();
      let line = null;
      for (const it of items) {
        const el = this.seg(it.id, it.cont, it.cells, it.img);
        if (!(it.cont && line)) {
          line = document.createElement('div');
          line.className = 'iw-line';
          frag.append(line);
        } else {
          tightenSegEnd(line.lastElementChild);
        }
        line.append(el);
      }
      return frag;
    }

    // The first history element in view and its offset, to keep it in place
    // while lines come in above it.
    anchor() {
      const top = this.root.getBoundingClientRect().top;
      for (const el of this.histEl.children) {
        const rect = el.getBoundingClientRect();
        if (rect.bottom > top) return { el, offset: rect.top - top };
      }
      return null;
    }

    restoreAnchor(a) {
      if (!a.el.isConnected) return;
      const top = this.root.getBoundingClientRect().top;
      this.root.scrollTop += a.el.getBoundingClientRect().top - top - a.offset;
    }

    recomputeFrom() {
      const h = this.hist;
      const top = this.histEl.firstElementChild;
      if (!top) h.from = h.next;
      else if (top.classList.contains('iw-gap')) h.from = Number(top.dataset.from);
      else h.from = Number(top.firstElementChild.dataset.id);
    }

    dropBefore(first) {
      const h = this.hist;
      h.first = first;
      for (const [id, el] of h.segs) {
        if (id >= first) continue;
        const line = el.parentElement;
        el.remove();
        h.segs.delete(id);
        if (line && !line.childElementCount) line.remove();
      }
      if (h.gaps) {
        for (const gap of [...this.histEl.querySelectorAll(':scope > .iw-gap')]) {
          const from = Number(gap.dataset.from);
          const to = Number(gap.dataset.to);
          if (to <= first) {
            gap.remove();
            h.gaps--;
          } else if (from < first) {
            this.setGap(gap, first, to);
          }
        }
      }
      this.recomputeFrom();
      this.updateMore();
    }

    // Keeps at most MAX_LINES history lines in the page; older ones are
    // fetched again when shown.
    trimHistory() {
      const h = this.hist;
      if (h.segs.size <= MAX_LINES) return;
      const before = this.root.scrollHeight;
      while (h.segs.size > MAX_LINES * 0.9) {
        const top = this.histEl.firstElementChild;
        if (!top) break;
        if (top.classList.contains('iw-line')) for (const el of top.children) h.segs.delete(Number(el.dataset.id));
        else if (top.classList.contains('iw-gap')) h.gaps--;
        top.remove();
      }
      this.recomputeFrom();
      // They pile up while hidden.
      for (const seg of this.urlLines) if (!seg.isConnected) this.urlLines.delete(seg);
      if (!this.stick) this.root.scrollTop -= before - this.root.scrollHeight;
      this.updateMore();
    }

    request(before, count) {
      if (this.hist.requested !== -1) return;
      this.hist.requested = before;
      this.options.send(message(KIND.history, uvarints(before, Math.min(count, 1000))));
    }

    updateMore() {
      const h = this.hist;
      const hide = this.alt || h.from <= h.first;
      if (this.more.hidden !== hide) this.more.hidden = hide;
      if (!hide) {
        const text = t('term.loadingHistory');
        if (this.more.textContent !== text) this.more.textContent = text;
      }
    }

    // Fetches the lines in view (or about to be): a gap, or those above the
    // top of what is shown.
    maybeFetch() {
      const h = this.hist;
      this.updateMore();
      if (this.alt || h.requested !== -1 || (h.from <= h.first && h.gaps === 0)) return;
      const view = this.root.getBoundingClientRect();
      // Hidden (display:none), every gap would look in view: fit fetches
      // once shown.
      if (!view.height) return;
      const margin = view.height;
      if (h.gaps) {
        for (const gap of this.histEl.querySelectorAll(':scope > .iw-gap')) {
          const rect = gap.getBoundingClientRect();
          if (rect.bottom >= view.top - margin && rect.top <= view.bottom + margin) {
            const from = Number(gap.dataset.from);
            const to = Number(gap.dataset.to);
            // About two screens, from the end nearest the view.
            const count = Math.min(PAGE, Math.ceil(2 * view.height / this.cellH) + 1);
            if (rect.bottom <= view.bottom + margin) this.request(to, count);
            else this.request(Math.min(to, from + count), count);
            return;
          }
        }
      }
      if (h.from > h.first && this.root.scrollTop <= margin) this.request(h.from, PAGE);
    }

    // ------------------------------------------------------------ drawing

    schedule() {
      if (this.frame !== null || !this.drawn()) return;
      this.frame = requestAnimationFrame(() => { this.frame = null; this.render(); });
    }

    // Syncs .iw-screen's row elements to this.rowEls with the minimum number
    // of DOM moves: keeps a longest increasing subsequence in place so scroll
    // regions, fixed footers and arbitrary permutations never detach steady rows.
    syncRowOrder() {
      const at = new Map();
      for (let el = this.screen.firstChild; el && el !== this.cursorEl; el = el.nextSibling) at.set(el, at.size);
      const pos = this.rowEls.map((el) => at.get(el));
      const tails = [], prev = [];
      for (let i = 0; i < pos.length; i++) {
        const p = pos[i];
        let lo = 0, hi = tails.length;
        while (lo < hi) {
          const mid = (lo + hi) >> 1;
          if (pos[tails[mid]] < p) lo = mid + 1; else hi = mid;
        }
        prev[i] = lo > 0 ? tails[lo - 1] : -1;
        tails[lo] = i;
      }
      const keep = new Set();
      for (let i = tails.length ? tails[tails.length - 1] : -1; i >= 0; i = prev[i]) keep.add(i);
      let anchor = this.cursorEl;
      for (let i = this.rowEls.length - 1; i >= 0; i--) {
        const el = this.rowEls[i];
        if (!keep.has(i)) this.screen.insertBefore(el, anchor);
        anchor = el;
      }
    }

    render() {
      if (this.rowsReordered) {
        this.rowsReordered = false;
        this.syncRowOrder();
      }
      if (this.hotDropped) {
        this.hotDropped = false;
        this.lightLink();
      }
      const drawn = this.dirty.size > 0;
      for (const y of this.dirty) {
        const el = this.rowEls?.[y];
        const row = this.grid[y];
        if (!el || !row) continue;
        this.renderRow(el, row, this.under?.get(y));
      }
      if (drawn) { this.decorateScreenLinks(this.dirty); if (this.hotGroup) this.lightLink(); if (this.hint) this.drawHint(); }
      if (this.urlLines.size) {
        const histLines = new Set();
        for (const seg of this.urlLines) {
          const line = seg.closest?.('.iw-line') || seg;
          if (line.isConnected) histLines.add(line);
        }
        for (const line of histLines) decorateURLs([line]);
        this.urlLines.clear();
      }
      this.dirty.clear();
      this.placeCursor();
      if (this.stick) this.keepBottom();
      if (this.selEl.firstChild) this.drawSelection();
      this.ack();
      this.maybeFetch();
      if (this.cursorMoved) { this.cursorMoved = false; this.options.onCursor?.(); }
    }

    renderRow(el, row, hide) {
      const cells = row.cells;
      let end = cells.length;
      while (end > 0 && cells[end - 1].s === 0 && cells[end - 1].t === ' ') end--;
      const hasImg = !!row.img?.length;
      if (end === 0 && !hasImg) {
        if (el.firstChild) el.textContent = '';
        return;
      }
      if (!hasImg) {
        let plain = true;
        let text = '';
        for (let i = 0; i < end; i++) {
          const c = cells[i];
          if (c.w !== 1 || c.s !== 0 || (hide && i >= hide[0] && i < hide[1])) { plain = false; break; }
          const t = c.t || ' ';
          if (t.length !== 1) { plain = false; break; }
          const code = t.charCodeAt(0);
          if (code < 0x20 || code >= 0x7f) { plain = false; break; }
          text += t;
        }
        if (plain) {
          if (el.childNodes?.length === 1 && el.firstChild?.nodeType === 3) {
            if (el.firstChild.nodeValue !== text) el.firstChild.nodeValue = text;
          } else {
            el.textContent = text;
          }
          return;
        }
      }
      if (typeof document !== 'undefined' && typeof document.createDocumentFragment === 'function') {
        const frag = document.createDocumentFragment();
        this.renderCells(cells, frag, true, hide, end);
        this.renderImages(row.img, frag);
        el.replaceChildren(frag);
      } else {
        el.replaceChildren();
        this.renderCells(cells, el, true, hide, end);
        this.renderImages(row.img, el);
      }
    }

    // Lights up every piece of the hovered link: the pieces showing its URL
    // on the hovered row and on the rows next to it that show it too (a
    // wrapped URL), not the same URL further away.
    lightLink() {
      for (const p of this.root.querySelectorAll('.iw-url-hot')) p.classList.remove('iw-url-hot');
      const g = this.hotGroup;
      if (!g) return;
      // The pieces showing the URL: an application's hyperlinks to it and
      // the URL text found in the output.
      const url = g.slice(1);
      const pieces = (row) => [...row.querySelectorAll('[data-link], .iw-url')].filter((p) => p.matches('[data-link]') ? this.links.get(Number(p.dataset.link)) === url : p.dataset.url === url);
      // The history's rows (a line's segments; a gap of lines not fetched
      // shows no URL, so the rows either side are not next to each other),
      // then the screen's.
      const rows = [...this.histEl.querySelectorAll('.iw-seg, .iw-gap'), ...this.rowEls];
      const at = rows.indexOf(this.hotRow);
      if (at < 0 || !pieces(rows[at]).length) return;
      let from = at, to = at;
      while (from > 0 && pieces(rows[from - 1]).length) from--;
      while (to < rows.length - 1 && pieces(rows[to + 1]).length) to++;
      for (const row of rows.slice(from, to + 1)) for (const p of pieces(row)) p.classList.add('iw-url-hot');
    }

    // Rows from..to-1 of the screen as links.js reads them.
    screenRows(from = 0, to = this.grid.length) {
      return this.grid.slice(from, to).map((row) => {
        const cells = [];
        row.cells.forEach((c, x) => { if (c.w !== 0) for (const ch of (c.t || ' ')) cells.push({ c: ch, x }); });
        return { cells, wrapped: !!row.cont };
      });
    }

    // The file path at a screen cell, over the rows the terminal wrapped.
    // Paths are found only when asked (a click, a tap, a hover with Ctrl or
    // ⌘): finding them on every frame slows typing.
    pathAt(row, col) {
      if (!window.IwatoLinks || !this.grid[row]) return null;
      let top = row, bottom = row + 1;
      while (top > 0 && this.grid[top].cont) top--;
      while (this.grid[bottom]?.cont) bottom++;
      // An application's hyperlink to a file: the cells it covers, wrapped
      // rows included.
      const linkOf = (y, x) => this.styles.get(this.grid[y].cells[x]?.s)?.link;
      const id = linkOf(row, col);
      const target = id && this.links.has(id) ? this.hyperlink(id) : null;
      if (window.IwatoLinks.pathOf(target)) {
        let [sy, sx, ey, ex] = [row, col, row, col];
        for (;;) {
          if (sx > 0 && linkOf(sy, sx - 1) === id) sx--;
          else if (sx === 0 && sy > top && linkOf(sy - 1, this.cols - 1) === id) { sy--; sx = this.cols - 1; } else break;
        }
        for (;;) {
          if (ex < this.cols - 1 && linkOf(ey, ex + 1) === id) ex++;
          else if (ex === this.cols - 1 && ey + 1 < bottom && linkOf(ey + 1, 0) === id) { ey++; ex = 0; } else break;
        }
        return { url: target, start: { x: sx + 1, y: sy }, end: { x: ex + 1, y: ey } };
      }
      const at = (p) => (row - p.y) || (col + 1 - p.x);
      return window.IwatoLinks.wrappedLinks(this.screenRows(top, bottom), this.cols, top)
        .find((l) => at(l.start) >= 0 && at(l.end) <= 0 && window.IwatoLinks.pathOf(l.url)) || null;
    }

    // Underlines the path under the pointer while Ctrl or ⌘ is held, when
    // options.openable says it opens.
    drawHint() {
      clearTimeout(this.hintTimer);
      const h = this.hint;
      const link = h && (h.ctrlKey || h.metaKey) ? this.pathAt(h.row, h.col) : null;
      const show = (ok) => {
        this.hintShown = ok ? link : null;
        this.root.classList.toggle('iw-pointer', ok);
        this.hintEl.replaceChildren();
        if (!ok) return;
        for (let y = link.start.y; y <= link.end.y; y++) {
          const from = y === link.start.y ? link.start.x - 1 : 0;
          const to = y === link.end.y ? link.end.x : this.cols;
          const line = document.createElement('div');
          line.style.transform = 'translate(' + from * this.cellW + 'px,' + y * this.cellH + 'px)';
          line.style.width = (to - from) * this.cellW + 'px';
          this.hintEl.append(line);
        }
      };
      const was = this.hintShown;
      if (link && was && link.url === was.url && link.start.x === was.start.x && link.start.y === was.start.y) { show(true); return; }
      show(false);
      if (!link) return;
      const openable = this.options.openable || (() => true);
      // Asking may go to the server: not while the pointer only passes by.
      this.hintTimer = setTimeout(() => Promise.resolve(openable(link.url)).then((ok) => { if (ok && this.hint === h) show(true); }), 150);
    }

    // Underlines the screen's URLs as links.js finds them: across rows the
    // terminal wrapped and rows an application wrapped itself at the edge
    // (Claude Code), also inside a frame. Every piece of one URL carries it
    // whole and lights up with the others.
    decorateScreenLinks(dirty) {
      if (!window.IwatoLinks || !this.rowEls) return;
      const n = this.grid.length;
      const rows = [];
      const row = (y) => y < n ? (rows[y] ??= this.screenRows(y, y + 1)[0]) : undefined;
      const prev = this.linkLines?.cols === this.cols && this.linkLines.n === n ? this.linkLines.lines : null;
      const kept = new Set(prev);
      const lines = window.IwatoLinks.screenLines(row, n, this.cols, prev, dirty);
      this.linkLines = { n, cols: this.cols, lines };
      const old = this.screenLinks || new Map();
      if (!prev) for (const y of old.keys()) if (y >= n) old.delete(y);
      for (const line of lines) {
        if (kept.has(line)) continue;
        const pieces = new Map(line.pieces);
        for (let y = line.start; y < line.end; y++) {
          const list = pieces.get(y);
          const sig = list && JSON.stringify(list);
          // Rows left as they were keep their elements: replacing the one
          // under a press would lose the click.
          const el = this.rowEls[y];
          const had = old.has(y);
          if (!dirty.has(y) && sig === old.get(y)?.sig) continue;
          if (list) old.set(y, { list, sig }); else old.delete(y);
          if (!el) continue;
          if (had && el.firstElementChild) {
            for (const u of [...el.querySelectorAll('.iw-url')]) u.replaceWith(...u.childNodes);
            el.normalize();
          }
          if (!list) continue;
          // Text offsets of the cells, as renderCells draws them.
          const offset = [];
          let at = 0;
          this.grid[y].cells.forEach((c, x) => { offset[x] = at; if (c.w !== 0) at += (c.t || ' ').length; });
          offset[this.grid[y].cells.length] = at;
          for (const p of [...list].reverse()) wrapText(el, offset[p.from], offset[p.to + 1] ?? at, p.url);
        }
      }
      this.screenLinks = old;
    }

    // Draws cells into parent: runs of a style in a span, ASCII as text,
    // other characters in boxes of their cell width (fonts differ in width).
    // The cells [hide[0], hide[1]) keep their text but are not shown.
    renderCells(cells, parent, grid, hide, end) {
      if (end === undefined) {
        end = cells.length;
        if (grid) while (end > 0 && cells[end - 1].s === 0 && cells[end - 1].t === ' ') end--;
      }
      let span = parent;
      let style = 0;
      let hidden = false;
      let text = '';
      const flush = () => { if (text) { span.append(text); text = ''; } };
      for (let i = 0; i < end; i++) {
        const c = cells[i];
        if (c.w === 0) continue;
        const h = !!hide && i >= hide[0] && i < hide[1];
        if (c.s !== style || h !== hidden) {
          flush();
          style = c.s;
          hidden = h;
          if (style === 0 && !hidden) span = parent;
          else {
            span = document.createElement('span');
            span.className = style && hidden ? 'iw-s' + style + ' iw-hide' : style ? 'iw-s' + style : 'iw-hide';
            const link = style ? this.styles.get(style)?.link : 0;
            if (link) span.dataset.link = String(link);
            parent.append(span);
          }
        }
        const t = c.t || ' ';
        const code = t.charCodeAt(0);
        if (c.w === 1 && t.length === 1 && code >= 0x20 && code < 0x7f) { text += t; continue; }
        flush();
        const box = document.createElement('span');
        const block = t.length === 1 ? blockShapes.get(code) : undefined;
        let sym = '';
        const st = c.s ? this.styles.get(c.s) : null;
        const lined = !!st && (st.underline || st.link || (st.flags & (FLAG.strike | FLAG.overline)));
        if (c.w === 1 && t.length === 1 && !block && !lined) {
          const small = smallHWSymbol(code);
          const wide = !small && wideHWSymbol(code);
          if (small || wide) {
            const prev = i > 0 ? cells[i - 1] : null;
            const prevSym = !!prev && prev.w === 1 && (prev.t || ' ').length === 1 && hwSymbol((prev.t || ' ').charCodeAt(0));
            const next = i + 1 < cells.length ? cells[i + 1] : null;
            const nextBlank = !prevSym && (next
              ? next.w === 1 && (next.t || ' ') === ' ' && next.s === c.s && !(hide && i + 1 >= hide[0] && i + 1 < hide[1])
              : !grid && i + 1 === end && (!this.cols || end < this.cols) && c.s === 0);
            sym = small ? (nextBlank ? ' iw-sym-w' : ' iw-sym-t') : (nextBlank ? ' iw-sym-fw' : ' iw-sym-f');
          }
        }
        box.className = (c.w === 2 ? 'iw-c2' : 'iw-c1') + (block ? ' iw-blk' : sym);
        if (block) box.style.cssText = block;
        box.textContent = t;
        span.append(box);
      }
      flush();
    }

    // Draws the images over a row or a history line: each fragment is the
    // placement's part on this row, in a box a row high at its column.
    // They hang from an empty box at the start, which takes no text, so
    // the text's offsets stay as they are.
    renderImages(frags, parent) {
      if (!frags?.length) return;
      const hold = document.createElement('span');
      hold.className = 'iw-imgs';
      const cells = (v, unit) => 'calc(' + v + ' * var(' + unit + '))';
      for (const f of frags) {
        const p = this.places.get(f.p);
        if (!p) continue;
        const box = document.createElement('span');
        box.className = 'iw-img' + (p.z < 0 ? ' iw-under' : '');
        box.style.left = cells(p.x, '--iw-cw');
        box.style.width = cells((p.offX + p.w) / 1000, '--iw-cw');
        const pic = document.createElement('span');
        pic.className = 'iw-pic';
        pic.dataset.img = String(p.image);
        // Cells per pixel of the image.
        const sx = p.w / p.srcW / 1000;
        const sy = p.h / p.srcH / 1000;
        Object.assign(pic.style, {
          left: cells(p.offX / 1000, '--iw-cw'), top: cells(p.offY / 1000 - f.y, '--iw-ch'),
          width: cells(p.w / 1000, '--iw-cw'), height: cells(p.h / 1000, '--iw-ch'),
          backgroundSize: cells(p.imageW * sx, '--iw-cw') + ' ' + cells(p.imageH * sy, '--iw-ch'),
          backgroundPosition: cells(-p.srcX * sx, '--iw-cw') + ' ' + cells(-p.srcY * sy, '--iw-ch'),
        });
        const url = this.imageURL(p.image);
        if (url) pic.style.backgroundImage = 'url("' + url + '")';
        box.append(pic);
        hold.append(box);
      }
      parent.prepend(hold);
    }

    // The image's URL once it came; asks for it the first time.
    imageURL(key) {
      let im = this.images.get(key);
      if (!im) {
        im = { url: null, buf: null, got: 0 };
        this.images.set(key, im);
        this.toAsk.push(key);
        this.askImages();
      }
      return im.url;
    }

    askImages() {
      while (this.asked < MAX_ASKED && this.toAsk.length) {
        this.asked++;
        this.options.send(message(KIND.image, uvarints(this.toAsk.shift())));
      }
    }

    // A piece of an image (it comes in pieces after frames); once whole it
    // is shown where it is placed.
    imagePiece(r) {
      const key = r.u(); const total = r.u(); const off = r.u();
      const data = r.b.subarray(r.i);
      const im = this.images.get(key);
      if (!im || im.url !== null) return;
      const done = () => { this.asked = Math.max(0, this.asked - 1); this.askImages(); };
      if (total === 0 || total > MAX_IMAGE || off + data.length > total) { im.url = ''; im.buf = null; done(); return; }
      if (!im.buf || im.buf.length !== total) { im.buf = new Uint8Array(total); im.got = 0; }
      im.buf.set(data, off);
      im.got += data.length;
      if (im.got < total) return;
      done();
      im.url = URL.createObjectURL(new Blob([im.buf], { type: 'image/png' }));
      im.buf = null;
      for (const el of this.root.querySelectorAll('.iw-pic[data-img="' + key + '"]')) el.style.backgroundImage = 'url("' + im.url + '")';
      // Images no longer shown go; they are asked for again if they come back.
      if (this.images.size > 64) {
        const shown = new Set([...this.root.querySelectorAll('.iw-pic')].map((el) => Number(el.dataset.img)));
        for (const [k, other] of this.images) {
          if (shown.has(k) || other.url === null) continue;
          if (other.url) URL.revokeObjectURL(other.url);
          this.images.delete(k);
        }
      }
    }

    // Draws the composing text from the cursor, wrapping at the row's end.
    // The cells under it are hidden, not just drawn over: a background
    // reaches past its row and rounds to device pixels unlike the composing
    // text, and showed as lines at its edges (Claude Code's cursor cell).
    drawPreedit() {
      const box = this.preedit;
      if (box.hidden && !this.under?.size) return;
      const lines = box.hidden ? [] : preeditLayout(this.preeditText || '', this.cursor.x, this.cursor.y, this.cols, this.rows);
      const under = new Map(lines.map((l) => [l.row, [l.col, l.col + l.chars.reduce((n, c) => n + c.w, 0)]]));
      if (JSON.stringify([...under]) !== JSON.stringify([...this.under || []])) {
        for (const y of [...this.under?.keys() || [], ...under.keys()]) this.dirty.add(y);
        this.under = under;
        this.schedule();
      }
      if (box.hidden) return;
      box.replaceChildren(...lines.map((l) => {
        const line = document.createElement('div');
        line.className = 'iw-preedit-line';
        line.style.transform = 'translate(' + l.col * this.cellW + 'px,' + l.row * this.cellH + 'px)';
        for (const c of l.chars) {
          const cell = document.createElement('span');
          cell.className = c.w === 2 ? 'iw-c2' : 'iw-c1';
          cell.textContent = c.t;
          line.append(cell);
        }
        return line;
      }));
    }

    placeCursor() {
      const c = this.cursor;
      const el = this.cursorEl;
      const cell = this.grid[c.y]?.cells[c.x];
      const wide = cell && cell.w === 2 ? 2 : 1;
      const shape = c.shape || 5; // the default: a blinking bar
      el.hidden = c.hidden;
      el.className = 'iw-cursor ' + (shape <= 2 ? 'iw-block' : shape <= 4 ? 'iw-under' : 'iw-bar') + (c.blink && shape % 2 === 1 ? ' iw-blink' : '') + (this.focused ? '' : ' iw-blur');
      el.style.transform = 'translate(' + c.x * this.cellW + 'px,' + c.y * this.cellH + 'px)';
      el.style.width = (shape <= 2 ? wide * this.cellW : shape <= 4 ? wide * this.cellW : 2) + 'px';
      this.input.style.transform = el.style.transform;
      this.drawPreedit();
    }

    defineStyle(id, st) {
      const theme = this.options.theme;
      let fg = color(st.fg, theme);
      let bg = color(st.bg, theme);
      if (st.flags & FLAG.inverse) [fg, bg] = [bg || theme.background, fg || theme.foreground];
      const rules = [];
      if (fg) rules.push('color:' + fg);
      if (bg) rules.push('background:' + bg);
      if (st.flags & FLAG.bold) rules.push('font-weight:bold');
      if (st.flags & FLAG.italic) rules.push('font-style:italic');
      if (st.flags & FLAG.dim) rules.push('opacity:.6');
      if (st.flags & FLAG.hidden) rules.push('color:transparent');
      const lines = [];
      if (st.underline) lines.push('underline');
      if (st.flags & FLAG.strike) lines.push('line-through');
      if (st.flags & FLAG.overline) lines.push('overline');
      if (lines.length) {
        rules.push('text-decoration-line:' + lines.join(' '));
        const styles = ['solid', 'solid', 'double', 'wavy', 'dotted', 'dashed'];
        if (st.underline) rules.push('text-decoration-style:' + (styles[st.underline] || 'solid'));
        if (st.ul) rules.push('text-decoration-color:' + color(st.ul, theme));
      }
      // One rule at a time: rewriting the text re-parses every rule, and
      // apps with gradients (Codex) define hundreds in seconds. The rules
      // live only in the CSSOM, so re-inserting the element would drop them.
      const sheet = this.styleSheet.sheet;
      sheet.insertRule('.iw-t' + this.id + ' .iw-s' + id + '{' + rules.join(';') + '}', sheet.cssRules.length);
    }

    // ------------------------------------------------------------ input

    sendInput(text) {
      if (text) this.options.input(text);
    }

    // Typing (and pasting) goes back to the bottom, as in other terminals;
    // mouse reports do not.
    typed(text) {
      this.toBottom();
      this.sendInput(this.options.mapInput ? this.options.mapInput(text) : text);
    }

    toBottom() {
      this.stick = true;
      this.keepBottom();
    }

    keepBottom() {
      this.root.scrollTop = this.root.scrollHeight;
      this.stuckTop = this.lastTop = this.root.scrollTop;
      this.lastMax = this.root.scrollHeight - this.root.clientHeight;
    }

    // The files of a clipboard or a drop (DataTransfer).
    static files(data) {
      if (!data) return [];
      const files = [];
      for (const item of Array.from(data.items || [])) {
        const file = item.kind === 'file' ? item.getAsFile() : null;
        if (file) files.push(file);
      }
      return files.length ? files : Array.from(data.files || []);
    }

    // The input message for the program's input text.
    static inputMessage(text) { return message(KIND.input, encoder.encode(text)); }

    // A ping (internal/termsync) and whether a server message is a pong.
    static pingMessage(nonce) { return message(KIND.ping, uvarints(nonce)); }
    static isPong(bytes) { return bytes[0] === KIND.pong; }

    paste(text) {
      text = String(text).replace(/\r\n?|\n/g, '\r');
      if (this.modes.bracketedPaste) text = '\x1b[200~' + text.replace(/\x1b\[201~/g, '') + '\x1b[201~';
      this.toBottom();
      this.sendInput(text);
    }

    focus() { this.input.focus({ preventScroll: true }); }

    attachInput() {
      const input = this.input;
      input.addEventListener('focus', () => { this.focused = true; this.placeCursor(); if (this.modes.focus) this.sendInput('\x1b[I'); });
      input.addEventListener('blur', () => { this.focused = false; this.placeCursor(); if (this.modes.focus) this.sendInput('\x1b[O'); });
      // The IME commits a word when the next one starts: compositionend
      // then at once compositionstart, with the new word already in the
      // field. Only the committed text (the event's data) is sent, and the
      // field is never emptied during a composition (that would break it):
      // what was sent of it is counted in sent and dropped once idle.
      this.sent = 0;
      input.addEventListener('compositionstart', () => {
        this.composing = true;
        this.root.classList.add('iw-composing');
        this.preeditText = '';
        this.preedit.hidden = false;
        this.drawPreedit();
      });
      input.addEventListener('compositionupdate', (event) => { this.preeditText = event.data || ''; this.drawPreedit(); });
      input.addEventListener('compositionend', (event) => {
        this.composing = false;
        this.root.classList.remove('iw-composing');
        this.preedit.hidden = true;
        this.preeditText = '';
        this.preedit.replaceChildren();
        this.drawPreedit();
        if (event.data) this.typed(event.data.replace(/\r\n?|\n/g, '\r'));
        this.sent = input.value.length;
        setTimeout(() => { if (!this.composing) this.flushInput(); }, 0);
      });
      input.addEventListener('input', (event) => { if (!this.composing && !event.isComposing) this.flushInput(); });
      input.addEventListener('keydown', (event) => this.keydown(event));
      // Text wins: copying from an office suite puts a picture of the
      // cells next to their text. Only a paste without text (a screenshot,
      // an image copied from a page) gives its files to the page.
      input.addEventListener('paste', (event) => {
        const text = event.clipboardData?.getData('text/plain');
        if (text) {
          event.preventDefault();
          this.paste(text);
          return;
        }
        const files = IwatoTerminal.files(event.clipboardData);
        if (!files.length || !this.options.onFiles) return;
        event.preventDefault();
        this.options.onFiles(files);
      });
      // Files dropped on the terminal (a local terminal pastes their paths).
      const dropping = (event) => !!this.options.onFiles && Array.from(event.dataTransfer?.types || []).includes('Files');
      this.root.addEventListener('dragover', (event) => {
        if (!dropping(event)) return;
        event.preventDefault();
        event.dataTransfer.dropEffect = 'copy';
      });
      this.root.addEventListener('drop', (event) => {
        if (!dropping(event)) return;
        event.preventDefault();
        const files = IwatoTerminal.files(event.dataTransfer);
        if (files.length) this.options.onFiles(files);
      });
      this.root.addEventListener('copy', (event) => {
        const text = this.selectionText();
        if (!text) return;
        event.preventDefault();
        event.clipboardData.setData('text/plain', text);
      });
    }

    // Sends what was typed into the field outside a composition.
    flushInput() {
      const value = this.input.value.slice(this.sent);
      this.input.value = '';
      this.sent = 0;
      if (value) this.typed(value.replace(/\r\n?|\n/g, '\r'));
    }

    drawSelection() {
      const sel = window.getSelection();
      const range = sel && sel.rangeCount && !sel.isCollapsed ? sel.getRangeAt(0) : null;
      if (!range || !range.intersectsNode(this.root)) {
        if (this.selEl.firstChild) this.selEl.replaceChildren();
        return;
      }
      const base = this.root.getBoundingClientRect();
      const ch = this.cellH;
      const unit = layoutUnit();
      // The selected text's boxes, grown to their rows and joined per row.
      const bands = new Map();
      const walker = document.createTreeWalker(range.commonAncestorContainer, NodeFilter.SHOW_TEXT);
      const part = document.createRange();
      for (let n = walker.currentNode.nodeType === 3 ? walker.currentNode : walker.nextNode(); n; n = walker.nextNode()) {
        if (!range.intersectsNode(n) || !this.root.contains(n)) continue;
        part.selectNodeContents(n);
        if (n === range.startContainer) part.setStart(n, range.startOffset);
        if (n === range.endContainer) part.setEnd(n, range.endOffset);
        // On the grid of its row (a history line may take several rows):
        // glyphs of other fonts (Japanese, box drawing) sit higher or lower.
        const line = n.parentElement?.closest('.iw-row, .iw-line');
        const lineTop = line ? line.getBoundingClientRect().top : null;
        for (const r of part.getClientRects()) {
          if (r.width < 0.5) continue;
          const mid = r.top + r.height / 2;
          const rowTop = lineTop === null ? mid - ch / 2 : lineTop + Math.floor((mid - lineTop) / ch) * ch;
          const top = Math.round((rowTop - base.top + this.root.scrollTop) * unit) / unit;
          if (!bands.has(top)) bands.set(top, []);
          bands.get(top).push([r.left - base.left, r.right - base.left]);
        }
      }
      const boxes = [];
      for (const [top, spans] of bands) {
        spans.sort((a, b) => a[0] - b[0]);
        let [from, to] = spans[0];
        for (const [a, b] of spans.slice(1)) {
          if (a <= to + 1) { to = Math.max(to, b); continue; }
          boxes.push([top, from, to]);
          [from, to] = [a, b];
        }
        boxes.push([top, from, to]);
      }
      this.selEl.replaceChildren(...boxes.map(([top, from, to]) => {
        const box = document.createElement('div');
        box.style.cssText = `top:${top}px;left:${from}px;width:${to - from}px;height:${ch}px`;
        return box;
      }));
    }

    selectionText() {
      const sel = window.getSelection();
      if (!sel || sel.isCollapsed || !this.root.contains(sel.anchorNode)) return '';
      return sel.toString().split('\n').map((l) => l.replace(/\s+$/, '')).join('\n');
    }

    keydown(event) {
      if (event.isComposing || this.composing) return;
      // With a Japanese IME on, Windows reports Ctrl+letter and the arrows
      // (with Home, End...) as keyCode 229 ("Process") although nothing is
      // being composed: send them from the physical key. Keys that may
      // commit a composition (Enter, Backspace...) are left to the IME.
      if (event.keyCode === 229) {
        if (/^(Arrow(Up|Down|Left|Right)|Home|End|PageUp|PageDown|Insert|Delete)$/.test(event.code || '')) {
          const seq = keySequence({ key: event.code, shiftKey: event.shiftKey, altKey: event.altKey, ctrlKey: event.ctrlKey, metaKey: event.metaKey }, this.modes);
          if (seq === null) return;
          event.preventDefault();
          this.typed(seq);
          return;
        }
        const letter = /^Key([A-Z])$/.exec(event.code || '');
        if (!(event.ctrlKey && !event.altKey && !event.metaKey && letter) || letter[1] === 'V' || letter[1] === 'C') return;
        event.preventDefault();
        this.typed(String.fromCharCode(letter[1].charCodeAt(0) - 64));
        return;
      }
      const ctrl = event.ctrlKey && !event.altKey && !event.metaKey;
      const key = event.key;
      // Copy while text is selected (Ctrl+Shift+C always copies).
      if (ctrl && key.toLowerCase() === 'c' && (event.shiftKey || this.selectionText())) {
        event.preventDefault();
        const text = this.selectionText();
        if (text) navigator.clipboard?.writeText(text).catch(() => {});
        window.getSelection()?.removeAllRanges();
        return;
      }
      if (ctrl && key.toLowerCase() === 'v' && !event.shiftKey) return; // the browser pastes
      const seq = keySequence(event, this.modes);
      if (seq === null) return;
      event.preventDefault();
      this.typed(seq);
    }

    // ------------------------------------------------------------ pointer

    // The cell at a point as mouse reports count it: 1-based, clamped.
    cellAt(clientX, clientY) {
      const rect = this.screen.getBoundingClientRect();
      const col = Math.min(this.cols, Math.max(1, Math.floor((clientX - rect.left) / this.cellW) + 1));
      const row = Math.min(this.rows, Math.max(1, Math.floor((clientY - rect.top) / this.cellH) + 1));
      return { col, row };
    }

    mouseReport(button, col, row, release, event) {
      let b = button;
      if (event) b += (event.shiftKey ? 4 : 0) + (event.altKey ? 8 : 0) + (event.ctrlKey ? 16 : 0);
      if (this.modes.encoding === 1006) return '\x1b[<' + b + ';' + col + ';' + row + (release ? 'm' : 'M');
      if (release) b = 3 + (b & ~3 & ~64);
      if (col > 223 || row > 223) return '';
      return '\x1b[M' + String.fromCharCode(32 + b, 32 + col, 32 + row);
    }

    attachPointer() {
      let down = -1;
      const tracking = () => this.modes.mouse !== 0;
      this.screen.addEventListener('mousedown', (event) => {
        if (!tracking() || event.shiftKey) return;
        // A click the page opens as a link (Ctrl/Cmd+click, a tap) is not
        // the app's too, or an app that opens links itself opens it again.
        if ((touchOnly || event.ctrlKey || event.metaKey) && this.linkAt(event)) return;
        event.preventDefault();
        this.focus();
        down = event.button;
        const { col, row } = this.cellAt(event.clientX, event.clientY);
        this.sendInput(this.mouseReport(event.button, col, row, false, event));
      });
      window.addEventListener('mouseup', (event) => {
        if (down < 0) return;
        const { col, row } = this.cellAt(event.clientX, event.clientY);
        if (this.modes.mouse !== 9) this.sendInput(this.mouseReport(down, col, row, true, event));
        down = -1;
      });
      let lastCell = '';
      this.screen.addEventListener('mousemove', (event) => {
        const any = this.modes.mouse === 1003;
        if (!tracking() || !(any || (this.modes.mouse === 1002 && down >= 0))) return;
        const { col, row } = this.cellAt(event.clientX, event.clientY);
        if (lastCell === col + ',' + row) return;
        lastCell = col + ',' + row;
        this.sendInput(this.mouseReport((down >= 0 ? down : 3) + 32, col, row, false, event));
      });
      // The wheel scrolls the page's history, or goes to an app that reads
      // the mouse. The alternate screen has no history: there the wheel and
      // swipes of an app that does not read the mouse (less, man) are arrow
      // keys, as other terminals do (xterm's alternate scroll, ?1007).
      const arrows = () => !tracking() && this.alt && !this.modes.noAltScroll;
      const toApp = () => tracking() || arrows();
      const scrollKeys = (n) => {
        const key = (this.modes.appCursor ? '\x1bO' : '\x1b[') + (n < 0 ? 'A' : 'B');
        this.sendInput(key.repeat(Math.abs(n)));
      };
      let carry = 0;
      this.root.addEventListener('wheel', (event) => {
        if (event.ctrlKey) return;
        if (!toApp()) return;
        event.preventDefault();
        if (event.shiftKey && !arrows()) {
          // The history, by hand: the root does not scroll on its own while
          // the app reads the mouse (see .iw-mouse), so that a wheel event
          // the browser stopped waiting for (a busy page) cannot scroll it.
          this.root.scrollTop += event.deltaMode === 1 ? event.deltaY * this.cellH : event.deltaY;
          return;
        }
        // One report per notch (an event of 100 px or more, or in lines),
        // as other terminals send, and per 50 px of a trackpad's smaller
        // steps: apps scroll a few lines per report.
        const d = event.deltaY;
        if (!d) return;
        let n;
        if (event.deltaMode !== 0 || Math.abs(d) >= 100) {
          n = Math.sign(d) * (event.deltaMode === 0 ? Math.floor(Math.abs(d) / 100) : 1);
          carry = 0;
        } else {
          if (Math.sign(carry) === -Math.sign(d)) carry = 0;
          carry += d;
          n = Math.trunc(carry / 50);
          carry -= n * 50;
        }
        if (!n) return;
        // Three lines a notch, as the browser scrolls.
        if (arrows()) { scrollKeys(3 * n); return; }
        const { col, row } = this.cellAt(event.clientX, event.clientY);
        this.sendInput(this.mouseReport(n < 0 ? 64 : 65, col, row, false, event).repeat(Math.abs(n)));
      }, { passive: false });
      // A swipe goes to an app that reads the mouse as wheel reports.
      let lastY = null;
      let swipe = 0;
      let cell = { col: 1, row: 1 };
      this.root.addEventListener('touchstart', (event) => {
        lastY = event.touches.length === 1 ? event.touches[0].clientY : null;
        if (lastY !== null) cell = this.cellAt(event.touches[0].clientX, lastY);
        swipe = 0;
      }, { passive: true });
      this.root.addEventListener('touchmove', (event) => {
        if (!toApp() || lastY === null || event.touches.length !== 1) return;
        // A long press drags the selection.
        const sel = document.getSelection();
        if (arrows() && !sel.isCollapsed && this.root.contains(sel.anchorNode)) return;
        event.preventDefault();
        const y = event.touches[0].clientY;
        swipe += y - lastY;
        lastY = y;
        // One report per row of finger travel.
        const step = Math.max(8, this.cellH);
        const n = Math.trunc(swipe / step);
        if (!n) return;
        swipe -= n * step;
        // A finger moving up shows what is below, as a page scrolls.
        if (arrows()) { scrollKeys(-n); return; }
        this.sendInput(this.mouseReport(n > 0 ? 64 : 65, cell.col, cell.row, false, null).repeat(Math.abs(n)));
      }, { passive: false });
      // A click without a selection types into the terminal; links open.
      // The pieces of one wrapped URL light up together.
      // A hyperlink an application marked (OSC 8) is one link too, over
      // however many rows and spans it takes.
      const groupOf = (node) => {
        // Claude Code marks each row of a URL as its own hyperlink (one per
        // row, all to the same URL): the URL is the link.
        const link = node?.closest?.('[data-link]');
        const target = link && this.links.get(Number(link.dataset.link));
        if (target) return 'U' + target;
        const piece = node?.closest?.('.iw-url');
        return piece ? 'U' + piece.dataset.url : null;
      };
      const hot = (event, on) => {
        // A tap's mouseover would leave the URL lit: touch has no hover.
        if (touchOnly) return;
        const node = on ? event.target : event.relatedTarget;
        const next = groupOf(node);
        // The row it is on: the same URL lights up only on the rows next to it.
        const row = next ? node.closest('.iw-row, .iw-seg') : null;
        if (next === this.hotGroup && row === this.hotRow) return;
        this.hotGroup = next;
        this.hotRow = row;
        this.lightLink();
      };
      this.root.addEventListener('mouseover', (event) => hot(event, true));
      const hint = (event) => {
        const next = touchOnly ? null : { ...this.screenCell(event.clientX, event.clientY), ctrlKey: event.ctrlKey, metaKey: event.metaKey };
        const h = this.hint;
        if (next?.row === h?.row && next?.col === h?.col && next?.ctrlKey === h?.ctrlKey && next?.metaKey === h?.metaKey) return;
        this.hint = next && next.col >= 0 ? next : null;
        this.pointer = event;
        this.drawHint();
      };
      this.root.addEventListener('mousemove', hint);
      this.root.addEventListener('mouseleave', () => { this.pointer = null; this.hint = null; this.drawHint(); });
      this.onModifier = (event) => {
        if (this.pointer && (event.key === 'Control' || event.key === 'Meta')) hint({ clientX: this.pointer.clientX, clientY: this.pointer.clientY, ctrlKey: event.ctrlKey, metaKey: event.metaKey });
      };
      window.addEventListener('keydown', this.onModifier);
      window.addEventListener('keyup', this.onModifier);
      this.root.addEventListener('mouseout', (event) => hot(event, false));
      // Links open on release, when it is on the link pressed: a redraw
      // during the press replaces the elements and the browser then sends
      // no click.
      let pressed = null;
      this.root.addEventListener('mousedown', (event) => { pressed = event.button === 0 ? this.linkAt(event) : null; });
      this.root.addEventListener('mouseup', (event) => {
        const url = pressed;
        pressed = null;
        if (url && event.button === 0 && this.linkAt(event) === url) this.options.onLink?.(url, event);
      });
      this.root.addEventListener('click', (event) => {
        const url = this.linkAt(event);
        // A path that does not open is plain text.
        if (url && (!window.IwatoLinks?.pathOf(url) || ((touchOnly || event.ctrlKey || event.metaKey) && this.options.openable?.(url) !== false))) return;
        if (!window.getSelection()?.toString()) this.focus();
      });
      // Selecting text leaves the focus on the terminal itself: focusing the
      // input would drop the selection. Copying keeps it; any other key goes
      // to the input as if typed there (the browser puts the key's text into
      // the element focused during keydown), so typing never goes nowhere.
      this.root.addEventListener('keydown', (event) => {
        if (event.target !== this.root || event.isComposing) return;
        if (/^(Control|Shift|Alt|Meta|OS|CapsLock|NumLock|ScrollLock)$/.test(event.key)) return;
        const copy = (event.ctrlKey || event.metaKey) && !event.altKey && (event.key.toLowerCase() === 'c' || event.key === 'Insert');
        if (copy && (event.shiftKey || event.metaKey || this.selectionText())) return; // the copy handler takes it
        this.focus();
        this.keydown(event);
      });
    }

    // The screen cell at a point: {row, col}, or {row} off the screen's rows.
    screenCell(x, y) {
      const rect = this.screen.getBoundingClientRect();
      const row = Math.floor((y - rect.top) / this.cellH);
      if (row < 0 || row >= this.rows) return { row: -1 };
      let col = Math.floor((x - rect.left) / this.cellW);
      const cells = this.grid[row]?.cells;
      if (!cells || col < 0 || col >= cells.length) return { row, col: -1 };
      if (cells[col].w === 0 && col > 0) col--;
      return { row, col };
    }

    hyperlink(id) {
      const url = this.links.get(id);
      return window.IwatoLinks ? window.IwatoLinks.hyperlinkTarget(url) : url;
    }

    // The link under the pointer: an OSC 8 link, or a URL or path in the text. On
    // the screen, from the cell, whatever element is on top of it.
    linkAt(event) {
      const { row, col } = this.screenCell(event.clientX, event.clientY);
      if (row >= 0) {
        if (col < 0) return null;
        const link = this.styles.get(this.grid[row].cells[col].s)?.link;
        if (link && this.links.has(link)) return this.hyperlink(link);
        return this.screenLinks?.get(row)?.list.find((p) => col >= p.from && col <= p.to)?.url || this.pathAt(row, col)?.url || null;
      }
      // An application's hyperlink first: its row shows only part of it.
      const linked = event.target.closest?.('[data-link]');
      if (linked && this.links.has(Number(linked.dataset.link))) return this.hyperlink(Number(linked.dataset.link));
      const url = event.target.closest?.('.iw-url');
      if (url) return url.dataset.url;
      const pos = document.caretPositionFromPoint?.(event.clientX, event.clientY);
      const range = pos ? { node: pos.offsetNode, offset: pos.offset } : (() => {
        const r = document.caretRangeFromPoint?.(event.clientX, event.clientY);
        return r ? { node: r.startContainer, offset: r.startOffset } : null;
      })();
      if (!range || !range.node) return null;
      const block = (range.node.nodeType === 1 ? range.node : range.node.parentElement)?.closest('.iw-row, .iw-line');
      if (!block) return null;
      let offset = 0;
      const walker = document.createTreeWalker(block, NodeFilter.SHOW_TEXT);
      for (let n = walker.nextNode(); n; n = walker.nextNode()) {
        if (n === range.node) { offset += range.offset; break; }
        offset += n.textContent.length;
      }
      const text = block.textContent;
      for (const m of findLinks(text)) {
        if (offset >= m.index && offset < m.index + m.length) return m.target;
      }
      return null;
    }

    // ------------------------------------------------------------ text

    // The history shown and the screen, as logical lines.
    textLines() {
      const out = [];
      if (!this.alt) for (const line of this.histEl.children) out.push(line.textContent.replace(/\s+$/, ''));
      for (const row of this.grid) {
        const text = row.cells.filter((c) => c.w !== 0).map((c) => c.t || ' ').join('').replace(/\s+$/, '');
        if (row.cont && out.length) out[out.length - 1] += text; else out.push(text);
      }
      while (out.length && out[out.length - 1] === '') out.pop();
      return out;
    }

    cursorRow() { return this.cursor.y; }

    dispose() {
      if (this.frame !== null) cancelAnimationFrame(this.frame);
      document.removeEventListener('selectionchange', this.onSelection);
      document.removeEventListener('visibilitychange', this.onVisibility);
      for (const im of this.images.values()) if (im.url) URL.revokeObjectURL(im.url);
      clearTimeout(this.hintTimer);
      window.removeEventListener('keydown', this.onModifier);
      window.removeEventListener('keyup', this.onModifier);
      this.root.remove();
    }
  }

  function trimCells(cells) {
    let end = cells.length;
    while (end > 0 && cells[end - 1].s === 0 && cells[end - 1].t === ' ') end--;
    return cells.slice(0, end);
  }

  const paletteNames = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white',
    'brightBlack', 'brightRed', 'brightGreen', 'brightYellow', 'brightBlue', 'brightMagenta', 'brightCyan', 'brightWhite'];

  // A screen.Color as CSS: '' for the default.
  function color(c, theme) {
    const kind = Math.floor(c / 0x1000000);
    const v = c % 0x1000000;
    if (kind === 2) return '#' + v.toString(16).padStart(6, '0');
    if (kind !== 1) return '';
    if (v < 16) return theme[paletteNames[v]];
    if (v < 232) {
      const n = v - 16;
      const level = (x) => (x ? 55 + 40 * x : 0);
      return 'rgb(' + level(Math.floor(n / 36)) + ',' + level(Math.floor(n / 6) % 6) + ',' + level(n % 6) + ')';
    }
    const g = 8 + 10 * (v - 232);
    return 'rgb(' + g + ',' + g + ',' + g + ')';
  }

  // URLs in the text look like links; they and file paths open with a click
  // with Ctrl or ⌘, or a tap (see linkAt).
  const findLinks = (text, paths) => window.IwatoLinks ? window.IwatoLinks.findLinks(text, paths) : [];
  const touchOnly = typeof matchMedia === 'function' && matchMedia('(hover: none)').matches;
  const urlTitle = () => touchOnly ? '' : t('term.linkTitle', { key: /Mac/.test(navigator.platform || '') ? '⌘' : 'Ctrl' });

  // Wraps text offsets [from, to) of el in link spans (one per text node).
  function wrapText(el, from, to, url) {
    const nodes = [];
    let at = 0;
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    for (let n = walker.nextNode(); n; n = walker.nextNode()) { nodes.push({ n, at }); at += n.length; }
    for (const { n, at: start } of nodes.reverse()) {
      const a = Math.max(from, start) - start;
      const b = Math.min(to, start + n.length) - start;
      if (a >= b) continue;
      if (b < n.length) n.splitText(b);
      const piece = a > 0 ? n.splitText(a) : n;
      const link = document.createElement('span');
      link.className = 'iw-url';
      link.dataset.url = url;
      if (urlTitle()) link.title = urlTitle();
      piece.replaceWith(link);
      link.append(piece);
    }
  }

  // Underlines the URLs in elements that hold one logical line (screen
  // rows joined by wrapping, or a history line's segments), also where a
  // URL crosses from one to the next. Each piece keeps the whole URL.
  function decorateURLs(els) {
    for (const el of els) {
      for (const u of [...el.querySelectorAll('.iw-url')]) u.replaceWith(...u.childNodes);
      el.normalize();
    }
    const nodes = [];
    let text = '';
    for (const el of els) {
      const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      for (let n = walker.nextNode(); n; n = walker.nextNode()) { nodes.push({ n, at: text.length }); text += n.data; }
    }
    if (!text.includes('://')) return;
    const matches = findLinks(text, false).map((m) => ({ url: m.target, start: m.index, end: m.index + m.length }));
    // Backwards, so that splitting a text node keeps the offsets before it.
    for (const m of matches.reverse()) {
      for (const { n, at } of [...nodes].reverse()) {
        const from = Math.max(m.start, at) - at;
        const to = Math.min(m.end, at + n.length) - at;
        if (from >= to) continue;
        if (to < n.length) n.splitText(to);
        const piece = from > 0 ? n.splitText(from) : n;
        const link = document.createElement('span');
        link.className = 'iw-url';
        link.dataset.url = m.url;
        if (urlTitle()) link.title = urlTitle();
        piece.replaceWith(link);
        link.append(piece);
      }
    }
  }

  // The bytes a key sends, or null when the browser or the text input
  // handles it (printable characters come through the input event).
  function keySequence(event, modes) {
    const key = event.key;
    if (event.metaKey) return null;
    const mod = (event.shiftKey ? 1 : 0) + (event.altKey ? 2 : 0) + (event.ctrlKey ? 4 : 0);
    const cursorKeys = { ArrowUp: 'A', ArrowDown: 'B', ArrowRight: 'C', ArrowLeft: 'D', Home: 'H', End: 'F' };
    if (cursorKeys[key]) {
      if (mod) return '\x1b[1;' + (mod + 1) + cursorKeys[key];
      return (modes.appCursor ? '\x1bO' : '\x1b[') + cursorKeys[key];
    }
    const tilde = { Insert: 2, Delete: 3, PageUp: 5, PageDown: 6, F5: 15, F6: 17, F7: 18, F8: 19, F9: 20, F10: 21, F11: 23, F12: 24 };
    if (tilde[key]) return '\x1b[' + tilde[key] + (mod ? ';' + (mod + 1) : '') + '~';
    const fkeys = { F1: 'P', F2: 'Q', F3: 'R', F4: 'S' };
    if (fkeys[key]) return mod ? '\x1b[1;' + (mod + 1) + fkeys[key] : '\x1bO' + fkeys[key];
    switch (key) {
      case 'Enter': return event.altKey ? '\x1b\r' : '\r';
      case 'Backspace': return event.ctrlKey ? '\x08' : event.altKey ? '\x1b\x7f' : '\x7f';
      case 'Tab': return event.shiftKey ? '\x1b[Z' : event.ctrlKey ? null : '\t';
      case 'Escape': return '\x1b';
    }
    if (key.length !== 1) return null;
    if (event.ctrlKey && !event.altKey) {
      const c = key.toLowerCase();
      if (c >= 'a' && c <= 'z') return String.fromCharCode(c.charCodeAt(0) - 96);
      const special = { '@': '\x00', ' ': '\x00', 2: '\x00', '[': '\x1b', 3: '\x1b', '\\': '\x1c', 4: '\x1c', ']': '\x1d', 5: '\x1d', '^': '\x1e', 6: '\x1e', '_': '\x1f', '-': '\x1f', 7: '\x1f', '?': '\x7f', 8: '\x7f', '/': '\x1f' };
      return special[key] ?? null;
    }
    if (event.altKey && !event.ctrlKey) {
      // Option on a Mac types characters; elsewhere Alt is Meta.
      if (/Mac/.test(navigator.platform || '')) return null;
      return '\x1b' + key;
    }
    return null;
  }

  window.IwatoTerminal = IwatoTerminal;
  window.IwatoTerminal.keySequence = keySequence;
  window.IwatoTerminal.decodeCells = decodeCells;
  window.IwatoTerminal.preeditLayout = preeditLayout;
})();
