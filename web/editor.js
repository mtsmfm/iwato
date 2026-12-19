// The files tab (ファイル): list the sandbox's files (the SFTP root: / with
// the standard image; paths are absolute), open a text file, edit it, save
// it, make, rename and delete files and folders (the + button, a row's
// menu: a PC's right click), move and copy them (the row's menu or Ctrl+X
// and Ctrl+C, then a bar that puts them in the folder shown, or Ctrl+V; a
// PC also drags a row onto a folder, Ctrl or Alt held copying), copy a
// path, upload files and folders (dropped on the list) or files (picked),
// download a file, or a folder as a zip (editor.go). Files open as tabs; Ctrl+P (⌘P) finds one (or a folder) in
// the home, /tmp and the workspace by words in its path, searched by the
// server (file_index.go), Ctrl+S (⌘S) saves; phones get the same as
// buttons. Like a file explorer, a list of one folder (remembered per
// sandbox; back, forward, up, breadcrumbs) sits beside the open file on a
// PC and takes turns with it on a phone; a file opened from elsewhere
// moves the list to its folder. A save names the version it was
// edited from: when the file changed meanwhile the server refuses it, and
// the page offers to reload or to overwrite; without unsaved changes it
// follows changes made elsewhere (watch). The text is CodeMirror 6
// (web/vendor/codemirror.js, built by scripts/build-codemirror.sh, loaded
// when the tab first shows): highlighting by the file's name, search,
// bracket matching, an undo history per open file. Without it (the bundle
// does not load, or no DOM in the unit tests) a textarea does the same
// minus those. An image (known by its name, or a file the server says is
// not text) opens as a read-only preview: an img of the raw route, which
// serves only images told by their content, under a sandboxing CSP. A
// Markdown file can show a preview (web/vendor/markdown.js, loaded when
// first shown) instead of the text or beside it. Audio and video (by the
// name) play in the same view from the media route, which streams them.
(() => {
  'use strict';
  // The UI's strings (web/i18n.js), looked up when used.
  const t = (key, params) => window.IwatoI18n.t(key, params);
  // A row dragged within the list (not files from elsewhere).
  const dragType = 'application/x-iwato-path';

  // marks gives the indexes of path that the search's words matched (A-Z in
  // any case, as the server folds them): each word's last occurrence, which
  // is most often in the name.
  function marks(query, path) {
    const fold = (v) => String(v).replace(/[A-Z]/g, (c) => c.toLowerCase());
    const low = fold(path);
    const out = new Set();
    for (const w of fold(query).split(/\s+/).map((v) => fold(tilde(v)))) { // a pasted /home/dev/… as shown
      if (!w) continue;
      const at = low.lastIndexOf(w);
      if (at >= 0) for (let k = 0; k < w.length; k++) out.add(at + k);
    }
    return out;
  }

  const maxTabs = 5; // open tabs; the saved ones used longest ago close first

  // The sandbox user's home (homeDir in config.go; editor/root says it).
  // Paths are absolute; the page shows the home as ~.
  let home = '/home/dev';

  // folderOf normalizes a folder typed in (or saved) to an absolute path
  // without a trailing slash: ~ is the home, and a relative path is taken
  // from it.
  function folderOf(value) {
    let v = String(value || '').trim();
    if (v === '' || v === '~' || v === '.') return home;
    if (v.startsWith('~/')) v = home + v.slice(1);
    else if (!v.startsWith('/')) v = home + '/' + v.replace(/^(\.\/)+/, '');
    const parts = [];
    for (const part of v.split('/')) {
      if (part === '' || part === '.') continue;
      if (part === '..') parts.pop();
      else parts.push(part);
    }
    return '/' + parts.join('/');
  }

  const tilde = (p) => p === home ? '~' : p.startsWith(home + '/') ? '~' + p.slice(home.length) : p;
  const dirOf = (p) => { const i = p.lastIndexOf('/'); return i <= 0 ? '/' : p.slice(0, i); };

  // lines splits a file's text by its line ending: a textarea turns CRLF
  // and a lone CR into LF, so the page edits LF text and saves it back with
  // the file's ending (an unchanged file saves byte for byte). A file that
  // mixes endings, or has a lone CR, is not opened: saving would change it.
  function lines(content) {
    if (!content.includes('\r')) return { eol: '\n', text: content };
    const rest = content.replace(/\r\n/g, '');
    if (rest.includes('\r') || rest.includes('\n')) return null;
    return { eol: '\r\n', text: content.replace(/\r\n/g, '\n') };
  }
  const mixedEnding = () => t('editor.mixedEnding');

  const mac = () => typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent || '');
  const coarse = () => typeof window !== 'undefined' && !!window.matchMedia?.('(pointer: coarse)').matches;
  const baseName = (p) => p.slice(p.lastIndexOf('/') + 1);
  const clock = () => window.IwatoI18n.time(Date.now(), { hour: '2-digit', minute: '2-digit' });
  const dirKey = (name) => 'iwato-editor-dir:' + name;
  const pinKey = (name) => 'iwato-editor-pins:' + name;
  const maxPins = 30;
  const narrow = () => typeof window !== 'undefined' && !!window.matchMedia?.('(max-width: 720px)').matches;
  const join = (dir, name) => (dir === '/' ? '' : dir) + '/' + name;
  // imageName: a name the preview opens without asking for text first (the
  // server decides by the content: editor.go editorImageType).
  const imageName = (p) => /\.(png|jpe?g|gif|webp|avif|svg|bmp|ico)$/i.test(p);
  // mediaKind: audio or video by the name (editor.go editorMediaTypes).
  const mediaKind = (p) => /\.(mp3|wav|ogg|oga|opus|m4a|aac|flac|weba)$/i.test(p) ? 'audio' : /\.(mp4|m4v|webm|ogv|mov|mkv)$/i.test(p) ? 'video' : '';
  const viewKey = 'iwato-editor-view';
  const savedView = () => {
    try { const v = localStorage.getItem(viewKey); return v === 'preview' || v === 'both' ? v : 'text'; } catch (_) { return 'text'; }
  };
  // The preview's images: at most this many per file, each this big.
  const maxPreviewImages = 30;
  const maxPreviewImage = 5 << 20;
  // duration: seconds as m:ss (h:mm:ss from an hour).
  const duration = (s) => {
    const n = Math.ceil(s), two = (v) => String(v).padStart(2, '0');
    return n >= 3600 ? Math.floor(n / 3600) + ':' + two(Math.floor(n / 60) % 60) + ':' + two(n % 60) : Math.floor(n / 60) + ':' + two(n % 60);
  };
  // dropMedia stops a closed tab's player and its download (the server's
  // SFTP lease goes with the request).
  const dropMedia = (doc) => {
    if (!doc?.media) return;
    doc.img.pause();
    doc.img.removeAttribute('src');
    doc.img.load();
  };
  // stampText: a modification time (Unix seconds) without the year when it
  // is this year's.
  const stampText = (s) => {
    const d = new Date(s * 1000);
    const opts = d.getFullYear() === new Date().getFullYear() ? { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' } : { year: 'numeric', month: 'numeric', day: 'numeric' };
    return window.IwatoI18n.date(d.getTime(), opts);
  };
  const sizeText = (n) => n < 1024 ? n + ' B' : n < 1048576 ? (n / 1024).toFixed(1) + ' KB' : n < 1073741824 ? (n / 1048576).toFixed(1) + ' MB' : (n / 1073741824).toFixed(2) + ' GB';
  // dirEntries checks a directory listing from the server (editor.go):
  // names without a slash, the kinds it knows, at most 2000.
  function dirEntries(data) {
    const kinds = new Set(['dir', 'file', 'symlink', 'other']);
    const entries = (Array.isArray(data?.entries) ? data.entries : [])
      .filter((e) => e && typeof e.name === 'string' && e.name && e.name !== '.' && e.name !== '..' && !e.name.includes('/') && kinds.has(e.kind))
      .slice(0, 2000)
      .map((e) => ({ name: e.name, kind: e.kind, to: e.to === 'dir' || e.to === 'file' ? e.to : '', size: Number.isFinite(e.size) ? e.size : 0, mtime: Number.isFinite(e.mtime) ? e.mtime : 0, heavy: e.heavy === true }));
    const total = Number.isFinite(data?.total) ? Math.max(data.total, entries.length) : entries.length;
    return { entries, total, truncated: data?.truncated === true };
  }

  // languageOf names the highlighting for a path (a key of the bundle's
  // languages), '' for plain text.
  function languageOf(path) {
    const name = baseName(String(path || '')).toLowerCase();
    if (name === 'dockerfile' || name.startsWith('dockerfile.') || name.endsWith('.dockerfile') || name === 'containerfile') return 'dockerfile';
    if (['.bashrc', '.bash_profile', '.profile', '.zshrc', '.zprofile', '.envrc'].includes(name)) return 'shell';
    if (['gemfile', 'rakefile', 'guardfile', 'podfile', 'vagrantfile'].includes(name)) return 'ruby';
    if (name === 'go.mod' || name === 'go.sum' || name === 'go.work') return '';
    if (name === 'cargo.lock' || name === 'uv.lock' || name === 'poetry.lock' || name === 'pipfile') return 'toml';
    const ext = name.includes('.') ? name.slice(name.lastIndexOf('.') + 1) : '';
    const byExt = {
      js: 'javascript', mjs: 'javascript', cjs: 'javascript', jsx: 'jsx', ts: 'typescript', mts: 'typescript', cts: 'typescript', tsx: 'tsx',
      json: 'json', jsonc: 'json', webmanifest: 'json', html: 'html', htm: 'html', svg: 'html', xml: 'html', vue: 'html', css: 'css',
      md: 'markdown', markdown: 'markdown', py: 'python', pyi: 'python', go: 'go', rs: 'rust', yaml: 'yaml', yml: 'yaml',
      sh: 'shell', bash: 'shell', zsh: 'shell', sql: 'sql', rb: 'ruby', rake: 'ruby', gemspec: 'ruby', toml: 'toml'
    };
    return byExt[ext] || '';
  }

  // tabText is what Tab inserts: a tab in Go and Makefiles, two spaces
  // elsewhere.
  const tabText = (path) => /(\.go|Makefile|\.mk)$/.test(path || '') ? '\t' : '  ';

  // The vendored bundles, each loaded once when first needed: the module
  // (window[name]), or null when it cannot be loaded.
  const bundles = {};
  function loadBundle(src, name) {
    if (bundles[src]) return bundles[src];
    if (typeof window !== 'undefined' && window[name]) return (bundles[src] = Promise.resolve(window[name]));
    if (typeof document === 'undefined' || !document.createElement || !document.head) return (bundles[src] = Promise.resolve(null));
    bundles[src] = new Promise((resolve) => {
      const script = document.createElement('script');
      script.src = src;
      script.addEventListener('load', () => resolve(window[name] || null));
      script.addEventListener('error', () => resolve(null));
      document.head.append(script);
    });
    return bundles[src];
  }
  const loadCodeMirror = () => loadBundle('/vendor/codemirror.js', 'IwatoCodeMirror');
  const loadMarkdown = () => loadBundle('/vendor/markdown.js', 'IwatoMarkdown');

  const escapeHTML = (s) => String(s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);

  // relativeTo resolves a relative link of the file at from (absolute) to
  // an absolute path; '' for anything else (a scheme, an absolute path,
  // above /).
  function relativeTo(from, href) {
    href = String(href || '');
    if (!href || /^[a-z][a-z0-9+.-]*:/i.test(href) || href[0] === '/' || href[0] === '#' || href[0] === '?') return '';
    let rel = href.replace(/[?#].*$/, '');
    try { rel = decodeURIComponent(rel); } catch (_) { return ''; }
    const parts = String(from).split('/');
    parts.pop();
    for (const part of rel.split('/')) {
      if (part === '' || part === '.') continue;
      if (part !== '..') parts.push(part);
      else if (parts.length <= 1) return '';
      else parts.pop();
    }
    return parts.join('/');
  }

  // markdownHTML renders GitHub-flavoured Markdown for the preview's
  // iframe. Raw HTML shows as text, only http(s) links are links, and an
  // image is image(href)'s data: URL or its alt text.
  let marked = null;
  let imageOf = null;
  function markdownHTML(MD, text, image) {
    if (!marked) {
      marked = new MD.Marked({ gfm: true });
      marked.use({
        renderer: {
          html: ({ text, block }) => block ? '<pre class="raw">' + escapeHTML(text) + '</pre>' : escapeHTML(text),
          link({ href, title, tokens }) {
            const inner = this.parser.parseInline(tokens);
            if (!/^https?:\/\//i.test(href)) return '<span class="link">' + inner + '</span>';
            return '<a href="' + escapeHTML(href) + '"' + (title ? ' title="' + escapeHTML(title) + '"' : '') + ' target="_blank" rel="noopener noreferrer">' + inner + '</a>';
          },
          image({ href, title, text }) {
            const src = imageOf?.(href) || '';
            if (!src) return '<span class="alt">' + escapeHTML(text || href) + '</span>';
            return '<img src="' + escapeHTML(src) + '" alt="' + escapeHTML(text) + '"' + (title ? ' title="' + escapeHTML(title) + '"' : '') + '>';
          }
        }
      });
    }
    imageOf = image;
    try { return marked.parse(String(text)); } finally { imageOf = null; }
  }

  // previewPage is the iframe's document: no script (the iframe's sandbox
  // too), images only as data:, the page's colours.
  function previewPage(body) {
    const names = ['--terminal', '--panel', '--text', '--muted', '--border', '--code-link', '--code-heading'];
    const root = typeof getComputedStyle === 'function' && typeof document !== 'undefined' ? getComputedStyle(document.documentElement) : null;
    const vars = names.map((n) => n + ':' + ((root?.getPropertyValue(n) || '').trim().replace(/[^#\w(),.% -]/g, '') || 'initial')).join(';');
    return '<!doctype html><html><head><meta charset="utf-8">' +
      '<meta http-equiv="Content-Security-Policy" content="default-src \'none\'; img-src data:; style-src \'unsafe-inline\'">' +
      '<style>:root{color-scheme:dark;' + vars + '}' +
      'html{background:var(--terminal);color:var(--text)}body{margin:0;padding:12px 16px;font:14px/1.65 Inter,"Noto Sans JP",-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;overflow-wrap:anywhere}' +
      'body>:first-child{margin-top:0}a{color:var(--code-link)}h1,h2,h3,h4,h5,h6{color:var(--code-heading);line-height:1.3;margin:1.3em 0 .5em}h1,h2{padding-bottom:.25em;border-bottom:1px solid var(--border)}' +
      'code,pre{font-family:ui-monospace,SFMono-Regular,Consolas,monospace;font-size:.88em}code{background:var(--panel);padding:.1em .35em;border-radius:4px}' +
      'pre{background:var(--panel);border:1px solid var(--border);border-radius:6px;padding:10px 12px;overflow:auto;overflow-wrap:normal}pre code{background:none;padding:0;font-size:1em}pre.raw{color:var(--muted)}' +
      'table{border-collapse:collapse;display:block;max-width:100%;overflow:auto}th,td{border:1px solid var(--border);padding:4px 10px}th{background:var(--panel)}' +
      'blockquote{margin:0 0 1em;padding:0 1em;border-left:3px solid var(--border);color:var(--muted)}img{max-width:100%}hr{border:0;border-top:1px solid var(--border)}' +
      'li:has(>input[type=checkbox]){list-style:none}li>input[type=checkbox]{margin:0 .4em 0 -1.3em;vertical-align:middle}.alt{color:var(--muted);border:1px dashed var(--border);border-radius:4px;padding:0 .3em}.link{text-decoration:underline dotted}' +
      '</style></head><body>' + body + '</body></html>';
  }

  // The search panel's and the folding's words (CodeMirror's phrases).
  const phrases = () => ({
    'Find': t('editor.cm.find'), 'Replace': t('editor.cm.replace'), 'next': t('editor.cm.next'), 'previous': t('editor.cm.previous'),
    'all': t('editor.cm.all'), 'match case': t('editor.cm.matchCase'), 'regexp': t('editor.cm.regexp'), 'by word': t('editor.cm.byWord'),
    'replace': t('editor.cm.replaceOne'), 'replace all': t('editor.cm.replaceAll'), 'close': t('common.close'),
    'Go to line': t('editor.cm.gotoLine'), 'go': t('editor.cm.go'), 'Fold line': t('editor.cm.fold'), 'Unfold line': t('editor.cm.unfold'),
    'folded code': t('editor.cm.folded')
  });

  // changed gives the part of a that differs from b, as [from, to, insert]
  // (the common start and end kept).
  function changed(a, b) {
    let from = 0;
    const max = Math.min(a.length, b.length);
    while (from < max && a.charCodeAt(from) === b.charCodeAt(from)) from++;
    let end = 0;
    while (end < max - from && a.charCodeAt(a.length - 1 - end) === b.charCodeAt(b.length - 1 - end)) end++;
    return [from, a.length - end, b.slice(from, b.length - end)];
  }

  // PlainText is the textarea the text falls back to. Tab indents (see
  // tabText) and Enter keeps the line's indent, as typed text (undo works).
  // Shift+Tab leaves the text area, so the keyboard can always get out.
  class PlainText {
    constructor(element, onEdit) {
      this.dom = element('textarea', 'editor-text');
      this.dom.spellcheck = false;
      for (const [k, v] of [['autocapitalize', 'off'], ['autocomplete', 'off'], ['autocorrect', 'off'], ['wrap', 'off'], ['aria-label', t('editor.content')]]) this.dom.setAttribute(k, v);
      this.onEdit = onEdit;
      this.dom.addEventListener('input', () => onEdit());
      this.dom.addEventListener('keydown', (event) => this.key(event));
    }
    get value() { return this.dom.value; }
    differs(content) { return this.dom.value !== content; }
    show(doc) {
      this.doc = doc;
      this.dom.readOnly = !!doc.readOnly;
      this.dom.value = doc.value;
      this.dom.setSelectionRange?.(doc.start, doc.end);
      this.dom.scrollTop = doc.scroll;
    }
    stash(doc) {
      doc.value = this.dom.value;
      doc.start = this.dom.selectionStart;
      doc.end = this.dom.selectionEnd;
      doc.scroll = this.dom.scrollTop;
    }
    clear() { this.doc = null; this.dom.value = ''; }
    replace(text) {
      const [from, to, insert] = changed(this.dom.value, text);
      const top = this.dom.scrollTop;
      this.dom.setRangeText(insert, from, to, 'preserve');
      this.dom.scrollTop = top;
    }
    focus() { this.dom.focus(); }
    refresh() {}
    goto(line, col) {
      const rows = this.dom.value.split('\n');
      const n = Math.min(Math.max(line, 1), rows.length) - 1;
      let at = 0;
      for (let i = 0; i < n; i++) at += rows[i].length + 1;
      at += Math.min(Math.max(col - 1, 0), rows[n].length);
      this.dom.setSelectionRange?.(at, at);
      const height = typeof getComputedStyle === 'function' ? parseFloat(getComputedStyle(this.dom).lineHeight) || 16 : 16;
      this.dom.scrollTop = Math.max(0, n * height - this.dom.clientHeight / 2);
    }
    key(event) {
      if (this.dom.readOnly) return;
      if (event.isComposing || event.ctrlKey || event.metaKey || event.altKey) return;
      const t = this.dom;
      let insert = null;
      if (event.key === 'Tab' && !event.shiftKey) {
        insert = tabText(this.doc?.path);
      } else if (event.key === 'Enter' && !event.shiftKey) {
        const before = t.value.slice(0, t.selectionStart);
        insert = '\n' + (before.slice(before.lastIndexOf('\n') + 1).match(/^[ \t]*/) || [''])[0];
        if (insert === '\n') return;
      } else {
        return;
      }
      event.preventDefault();
      if (!(typeof document !== 'undefined' && document.execCommand?.('insertText', false, insert))) {
        t.setRangeText(insert, t.selectionStart, t.selectionEnd, 'end');
        this.onEdit();
      }
    }
  }

  // The editor's colours and font: the page's tokens (styles.css), the
  // terminal's font. Made once.
  let themeMade = null;
  function codeTheme(CM) {
    if (!themeMade) themeMade = makeTheme(CM);
    return themeMade;
  }
  function makeTheme(CM) {
    return CM.EditorView.theme({
      '&': { color: 'var(--text)', backgroundColor: 'var(--terminal)', fontSize: '13px' },
      '&.cm-focused': { outline: 'none' },
      '.cm-scroller': { fontFamily: '"Iwato Emoji","Moralerspace Neon HW",ui-monospace,SFMono-Regular,Consolas,monospace', lineHeight: '1.55' },
      '.cm-content': { caretColor: 'var(--green)', padding: '10px 0' },
      '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--green)' },
      '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection': { backgroundColor: 'var(--code-selection)' },
      '.cm-activeLine': { backgroundColor: 'var(--code-active-line)' },
      '.cm-activeLineGutter': { backgroundColor: 'var(--code-active-line)', color: 'var(--text)' },
      '.cm-gutters': { backgroundColor: 'var(--terminal)', color: 'var(--code-gutter)', border: 'none', borderRight: '1px solid var(--border)' },
      '.cm-foldPlaceholder': { backgroundColor: 'var(--panel)', border: '1px solid var(--border)', color: 'var(--muted)' },
      '.cm-matchingBracket, &.cm-focused .cm-matchingBracket': { backgroundColor: 'var(--code-bracket)', outline: '1px solid var(--code-bracket-border)' },
      '.cm-nonmatchingBracket, &.cm-focused .cm-nonmatchingBracket': { backgroundColor: 'var(--code-bad-bracket)' },
      '.cm-searchMatch': { backgroundColor: 'var(--code-match)', outline: '1px solid var(--code-match-border)' },
      '.cm-searchMatch.cm-searchMatch-selected': { backgroundColor: 'var(--code-match-current)' },
      '.cm-selectionMatch': { backgroundColor: 'var(--code-selection-match)' },
      '.cm-panels': { backgroundColor: 'var(--panel)', color: 'var(--text)', fontFamily: 'var(--font)' },
      '.cm-panels.cm-panels-top': { borderBottom: '1px solid var(--border)' },
      '.cm-panels.cm-panels-bottom': { borderTop: '1px solid var(--border)' },
      '.cm-panel.cm-search, .cm-panel.cm-gotoLine': { padding: '6px 8px', fontSize: '12px' },
      '.cm-textfield': { backgroundColor: '#101418', color: 'var(--text)', border: '1px solid #39434a', borderRadius: '5px', padding: '3px 6px', font: '12px ui-monospace,SFMono-Regular,Consolas,monospace' },
      '.cm-button': { backgroundImage: 'none', backgroundColor: '#1d2229', color: '#c9d2df', border: '1px solid #343b46', borderRadius: '5px', padding: '3px 9px' },
      '.cm-button:active': { backgroundImage: 'none', backgroundColor: '#2a313a' },
      '.cm-panel.cm-search [name=close]': { color: 'var(--muted)' },
      '.cm-tooltip': { backgroundColor: 'var(--panel)', color: 'var(--text)', border: '1px solid var(--border)' }
    }, { dark: true });
  }

  // codeExtensions are what every CodeMirror text has: the basic setup
  // (line numbers, search, folding, history), wrapped lines, the words, the
  // highlighting of language (a key of the bundle's languages) and the theme.
  function codeExtensions(CM, { language = '', label = '', className = '' } = {}) {
    return [
      CM.basicSetup,
      CM.EditorState.phrases.of(phrases()),
      CM.EditorView.editorAttributes.of({ class: className }),
      CM.EditorView.contentAttributes.of({ spellcheck: 'false', autocorrect: 'off', autocapitalize: 'off', 'aria-label': label }),
      CM.EditorView.lineWrapping,
      CM.language(language),
      codeTheme(CM)
    ];
  }

  // CodeText is CodeMirror's view: one per panel, one state (text,
  // selection, undo history) per open file.
  class CodeText {
    constructor(CM, onEdit) {
      this.CM = CM;
      this.onEdit = onEdit;
      this.view = new CM.EditorView({ state: this.state('', '') });
      this.dom = this.view.dom;
    }
    state(text, path, selection, readOnly = false) {
      const CM = this.CM;
      const tab = tabText(path);
      // Tab: indents the selected lines, without a selection inserts
      // tabText. Shift+Tab unindents; Escape then Tab leaves the editor
      // (CodeMirror's own).
      const indent = (view) => {
        if (view.state.readOnly) return false;
        if (view.state.selection.ranges.some((r) => !r.empty)) return CM.indentMore(view);
        view.dispatch(view.state.replaceSelection(tab), { scrollIntoView: true, userEvent: 'input' });
        return true;
      };
      return CM.EditorState.create({
        doc: text,
        selection,
        extensions: [
          CM.keymap.of([{ key: 'Tab', run: indent, shift: CM.indentLess }]),
          CM.indentUnit.of(tab),
          CM.EditorState.tabSize.of(4),
          codeExtensions(CM, { language: languageOf(path), label: t('editor.content'), className: 'editor-text' }),
          CM.EditorView.updateListener.of((u) => { if (u.docChanged) this.onEdit(); }),
          readOnly ? CM.EditorState.readOnly.of(true) : []
        ]
      });
    }
    get value() { return this.view.state.doc.toString(); }
    differs(content) { return this.view.state.doc.length !== content.length || this.value !== content; }
    show(doc) {
      if (!doc.state) {
        const len = doc.value.length;
        doc.state = this.state(doc.value, doc.path, this.CM.EditorSelection.single(Math.min(doc.start || 0, len), Math.min(doc.end || 0, len)), !!doc.readOnly);
      }
      this.view.setState(doc.state);
      if (doc.snapshot) this.view.dispatch({ effects: doc.snapshot });
      else this.view.scrollDOM.scrollTop = doc.scroll || 0;
    }
    stash(doc) {
      doc.state = this.view.state;
      doc.value = this.view.state.doc.toString();
      doc.snapshot = this.view.scrollSnapshot?.();
      doc.scroll = this.view.scrollDOM.scrollTop;
    }
    clear() { this.view.setState(this.state('', '')); }
    // replace takes a change made elsewhere: outside the undo history, so
    // an undo cannot drop it and then save over it.
    replace(text) {
      const [from, to, insert] = changed(this.value, text);
      this.view.dispatch({ changes: { from, to, insert }, annotations: this.CM.Transaction.addToHistory.of(false) });
    }
    focus() { this.view.focus(); }
    goto(line, col) {
      const doc = this.view.state.doc;
      const l = doc.line(Math.min(Math.max(line, 1), doc.lines));
      const at = Math.min(l.from + Math.max(col - 1, 0), l.to);
      this.view.dispatch({ selection: { anchor: at }, effects: this.CM.EditorView.scrollIntoView(at, { y: 'center' }) });
    }
    // refresh measures again once the panel shows (it was display:none).
    refresh() { this.view.requestMeasure(); }
  }

  // TextPane is the panel's text: CodeMirror once the bundle is there,
  // else the textarea. Hidden until a text file shows.
  class TextPane {
    constructor(element, onEdit) {
      this.element = element;
      this.onEdit = onEdit;
      this.box = element('div', 'editor-text-box');
      this.box.hidden = true;
      this.impl = null;
    }
    // ready makes the editor (once): CodeMirror when it loads.
    ready() {
      if (!this.loading) {
        this.loading = loadCodeMirror().then((CM) => {
          try {
            this.impl = CM ? new CodeText(CM, this.onEdit) : null;
          } catch (error) {
            if (typeof console !== 'undefined') console.error('editor: CodeMirror failed', error);
            this.impl = null;
          }
          if (!this.impl) this.impl = new PlainText(this.element, this.onEdit);
          this.box.append(this.impl.dom);
          return this.impl;
        });
      }
      return this.loading;
    }
    get hidden() { return this.box.hidden; }
    set hidden(v) { this.box.hidden = v; }
    get value() { return this.impl ? this.impl.value : ''; }
    get dom() { return this.impl?.dom; }
    differs(content) { return this.impl ? this.impl.differs(content) : content !== ''; }
    show(doc) { this.impl?.show(doc); }
    stash(doc) { this.impl?.stash(doc); }
    clear() { this.impl?.clear(); }
    replace(text) { this.impl?.replace(text); }
    goto(line, col) { this.impl?.goto(line, col); }
    focus() { this.impl ? this.impl.focus() : this.box.focus?.(); }
    refresh() { this.impl?.refresh(); }
  }

  // mount puts a code editor for a form (the YAML boxes) into container
  // (or nowhere: the caller places .dom): CodeMirror with the editor tab's
  // setup and colours, a textarea until the bundle loads or when it cannot.
  // onChange gets the text after each edit. Returns { dom, value,
  // setValue, focus, refresh (after being hidden or moved), destroy }.
  function mount(container, { value = '', language = '', readOnly = false, onChange = null, label = '', className = '' } = {}) {
    const box = document.createElement('div');
    box.className = 'code-field' + (readOnly ? ' code-readonly' : '') + (className ? ' ' + className : '');
    let view = null;
    let area = null;
    let gone = false;
    const changed = () => { if (onChange) onChange(handle.value); };
    const viewOf = (CM, text, from, to, focused) => {
      const len = text.length;
      const extensions = [
        CM.indentUnit.of('  '),
        codeExtensions(CM, { language, label, className: 'code-text' }),
        CM.EditorView.updateListener.of((u) => { if (u.docChanged) changed(); })
      ];
      // Read-only text keeps the keyboard (to select, search, copy) but no
      // on-screen keyboard.
      if (readOnly) extensions.push(CM.EditorState.readOnly.of(true), CM.EditorView.contentAttributes.of({ inputmode: 'none' }));
      const v = new CM.EditorView({ state: CM.EditorState.create({ doc: text, selection: CM.EditorSelection.single(Math.min(from, len), Math.min(to, len)), extensions }) });
      box.replaceChildren(v.dom);
      if (focused) v.focus();
      return v;
    };
    const CMNow = typeof window !== 'undefined' ? window.IwatoCodeMirror : null;
    if (CMNow) {
      try { view = viewOf(CMNow, value, 0, 0, false); } catch (error) { view = null; }
    }
    if (!view) {
      area = document.createElement('textarea');
      area.className = 'text-input code-text';
      area.value = value;
      area.rows = 16;
      area.spellcheck = false;
      area.readOnly = readOnly;
      for (const [k, v] of [['autocapitalize', 'off'], ['autocomplete', 'off'], ['autocorrect', 'off'], ['wrap', 'off'], ['aria-label', label]]) area.setAttribute(k, v);
      area.addEventListener('input', changed);
      box.replaceChildren(area);
      if (!CMNow) {
        loadCodeMirror().then((CM) => {
          if (!CM || gone || !area) return;
          try {
            const focused = typeof document !== 'undefined' && document.activeElement === area;
            view = viewOf(CM, area.value, area.selectionStart || 0, area.selectionEnd || 0, focused);
            area = null;
          } catch (error) {
            if (typeof console !== 'undefined') console.error('editor: CodeMirror failed', error);
            view = null;
          }
        });
      }
    }
    const handle = {
      dom: box,
      get value() { return view ? view.state.doc.toString() : area.value; },
      setValue(text) {
        text = String(text);
        if (view) view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text } });
        else area.value = text;
      },
      focus() { view ? view.focus() : area.focus(); },
      refresh() { view?.requestMeasure(); },
      destroy() {
        gone = true;
        view?.destroy();
        box.remove();
      }
    };
    if (container) container.append(box);
    return handle;
  }

  // dropped reads the entries of a drop (FileSystemEntry) into the items to
  // upload: a folder brings the files in it, with their paths from the
  // drop (an empty folder is not made).
  async function dropped(entries) {
    const out = [];
    const walk = async (entry, prefix) => {
      if (entry.isFile) out.push({ path: prefix + entry.name, file: await new Promise((ok, no) => entry.file(ok, no)) });
      else if (entry.isDirectory) {
        const reader = entry.createReader();
        for (let batch; (batch = await new Promise((ok, no) => reader.readEntries(ok, no))).length;) {
          for (const e of batch) await walk(e, prefix + entry.name + '/');
        }
      }
    };
    for (const e of entries) await walk(e, '');
    return out;
  }

  // panel makes the EditorPanel class with the page's helpers.
  function panel({ element, button, panelHeader, api, askConfirm }) {
    return class EditorPanel {
      // selected tells whether the panel's sandbox is the one shown.
      constructor(sandbox, selected) {
        this.sandbox = sandbox;
        this.selected = selected || (() => true);
        this.docs = []; // {path, content (as saved), version, value, start, end, scroll}; an image: {path, image, img, width, height, size, fit}; audio or video adds media, url, duration, unplayable (img is the player)
        this.current = null;
        this.recent = [];
        this.found = null; // the last search's answer: {query, results, total, entries, truncated, via}
        this.matches = [];
        this.active = 0;
        this.seq = 0;
        // Without a folder saved, the folder is ~/work once the sandbox says
        // it has one (loadRoot).
        this.dirSaved = false;
        try {
          const saved = localStorage.getItem(dirKey(sandbox.name));
          this.dirSaved = saved !== null;
          this.dir = folderOf(saved || '');
        } catch (_) { this.dir = home; }
        // The list's folders: folder (absolute) ->
        // {entries, total, truncated, error, loading, stale}.
        this.dirs = {};
        this.back = [];
        this.forward = [];
        // On a phone the list and the file take turns.
        this.listOpen = true;
        // Pinned folders, per sandbox in this browser.
        this.pins = [];
        try {
          const saved = JSON.parse(localStorage.getItem(pinKey(sandbox.name)) || '[]');
          if (Array.isArray(saved)) this.pins = saved.filter((v) => typeof v === 'string' && v.startsWith('/')).slice(0, maxPins);
        } catch (_) { /* storage unavailable */ }
        const key = mac() ? '⌘' : 'Ctrl+';
        this.root = element('section', 'side-panel editor-panel');
        this.root.setAttribute('aria-label', t('tab.editor'));
        this.root.hidden = true;
        this.openButton = button('button-subtle', t('editor.open'), () => this.openQuick());
        this.openButton.title = t('editor.open.title', { key });
        this.saveButton = button('button-primary', t('common.save'), () => this.save());
        this.saveButton.title = t('editor.save.title', { key });
        this.closeButton = button('button-subtle', t('common.close'), () => this.onClose?.());

        // The address bar: back, forward, up, the folder as breadcrumbs (a
        // click beside them types a path).
        const nav = element('div', 'editor-nav');
        this.listButton = button('button-subtle button-icon editor-list-toggle', '', () => this.toggleList());
        this.listButton.title = t('editor.dir.toggle.title');
        this.listButton.setAttribute('aria-label', this.listButton.title);
        this.listButton.append(element('span', 'list-icon'));
        const navButton = (cls, glyph, key, action) => {
          const b = button('button-subtle button-icon ' + cls, glyph, action);
          b.title = t(key);
          b.setAttribute('aria-label', t(key));
          return b;
        };
        this.backButton = navButton('editor-back', '←', 'editor.dir.back', () => this.go(-1));
        this.forwardButton = navButton('editor-forward', '→', 'editor.dir.forward', () => this.go(1));
        this.upButton = navButton('editor-up', '↑', 'editor.dir.up', () => this.up());
        this.crumbs = element('div', 'editor-crumbs');
        this.crumbs.title = t('editor.folder.edit');
        this.crumbs.addEventListener('click', (event) => { if (!event.target?.closest?.('.editor-crumb')) this.editDir(true); });
        const editButton = navButton('editor-dir-edit', '✎', 'editor.folder.edit', () => this.editDir(true));
        this.pinButton = navButton('editor-pin-here', '', 'editor.pin.add', () => this.togglePin(this.dir));
        const folder = element('form', 'editor-folder');
        folder.hidden = true;
        this.folderForm = folder;
        this.dirInput = element('input', 'text-input editor-dir');
        this.dirInput.type = 'text';
        this.dirInput.placeholder = t('editor.folder.placeholder');
        this.dirInput.setAttribute('aria-label', t('editor.folder.label'));
        this.dirInput.autocomplete = 'off';
        this.dirInput.spellcheck = false;
        this.dirInput.setAttribute('autocapitalize', 'off');
        this.dirInput.value = tilde(this.dir);
        folder.append(this.dirInput);
        folder.addEventListener('submit', async (event) => {
          event.preventDefault();
          const value = this.dirInput.value;
          this.editDir(false);
          // A file's path (pasted) opens the file, its folder in the list.
          const p = folderOf(value);
          const st = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/stat?path=' + encodeURIComponent(p)).catch(() => null);
          if (st && !st.dir) this.open(p);
          else this.setDir(value);
        });
        this.dirInput.addEventListener('keydown', (event) => {
          if (event.key !== 'Escape') return;
          event.preventDefault();
          event.stopPropagation?.();
          this.editDir(false);
        });
        this.dirInput.addEventListener('blur', () => this.editDir(false, false));
        // Upload into the folder shown (phones have no drag and drop).
        this.uploadInput = element('input', '');
        this.uploadInput.type = 'file';
        this.uploadInput.multiple = true;
        this.uploadInput.hidden = true;
        this.uploadInput.addEventListener('change', () => {
          this.upload([...this.uploadInput.files].map((file) => ({ path: file.name, file })), this.dir);
          this.uploadInput.value = '';
        });
        this.uploadButton = navButton('editor-upload', '', 'editor.upload', () => this.uploadInput.click());
        // A new file or folder in the folder shown.
        const newItems = () => [
          { label: t('editor.new.file'), run: () => this.create(false), disabled: !this.writable(this.dir) },
          { label: t('editor.new.folder'), run: () => this.create(true), disabled: !this.writable(this.dir) }
        ];
        this.newButton = navButton('editor-new', '+', 'editor.new', () => {
          const r = this.newButton.getBoundingClientRect();
          this.openMenu(tilde(this.dir), newItems(), this.newButton, { x: r.left, y: r.bottom + 2 });
        });
        // A phone keeps back, up and the breadcrumbs; the rest of the bar is
        // in this menu, and uploads in a button over the list.
        this.navMore = navButton('editor-nav-more', '⋯', 'editor.more', () => this.openMenu(tilde(this.dir), [
          { label: t('editor.menu.forward'), run: () => this.go(1), disabled: !this.forward.length },
          { label: t('editor.folder.edit'), run: () => this.editDir(true) },
          { label: t(this.pins.includes(this.dir) ? 'editor.pin.remove' : 'editor.pin.add'), run: () => this.togglePin(this.dir) },
          ...newItems()
        ], this.navMore));
        nav.append(this.listButton, this.backButton, this.forwardButton, this.upButton, this.crumbs, folder, editButton, this.pinButton, this.newButton, this.uploadButton, this.uploadInput, this.navMore);
        this.pinBar = element('div', 'editor-pins');
        this.pinBar.setAttribute('aria-label', t('editor.pin.bar'));
        // Move or copy: the row's menu (or Ctrl+X, Ctrl+C) holds a file or
        // folder, and this bar puts it in the folder shown (or Ctrl+V).
        this.clipBar = element('div', 'editor-clip');
        this.clipBar.setAttribute('role', 'status');
        this.clipBar.hidden = true;
        this.clipText = element('span', 'editor-clip-text');
        this.clipHere = button('button-primary', '', () => this.paste());
        this.clipBar.append(this.clipText, this.clipHere, button('button-subtle', t('common.cancel'), () => this.setClip(null)));
        this.reloadList = button('button-subtle', t('editor.reloadList'), () => this.search(2));
        this.reloadList.title = t('editor.reloadList.title');

        this.tabs = element('div', 'editor-tabs');
        this.tabs.setAttribute('role', 'tablist');
        this.tabs.setAttribute('aria-label', t('editor.tabs'));
        // A Markdown file's view: the text, the preview, or both (not on a
        // phone), remembered per browser.
        this.viewSwitch = element('div', 'editor-view');
        this.viewSwitch.setAttribute('role', 'group');
        this.viewSwitch.setAttribute('aria-label', t('editor.view.label'));
        this.viewButtons = ['text', 'preview', 'both'].map((view) => {
          const b = button('editor-view-button', t('editor.view.' + view), () => this.setView(view));
          b.dataset.mode = view;
          return b;
        });
        this.viewButtons[2].title = t('editor.view.both.title');
        this.viewSwitch.append(...this.viewButtons);
        this.viewSwitch.hidden = true;
        this.bar = element('div', 'editor-bar');
        this.bar.append(this.tabs, this.viewSwitch);

        this.conflict = element('div', 'editor-conflict');
        this.conflict.setAttribute('role', 'alert');
        this.conflict.hidden = true;
        this.conflictText = element('span', 'editor-conflict-text');
        this.conflict.append(this.conflictText,
          button('button-subtle', t('editor.conflict.reload'), () => this.reload()),
          button('button-primary', t('editor.conflict.overwrite'), () => this.save(true)),
          button('button-subtle', t('common.cancel'), () => { this.conflict.hidden = true; this.focusText(); }));

        this.text = new TextPane(element, () => this.edited());
        // The preview: the sandbox's Markdown is untrusted, so it renders in
        // an iframe without scripts or this origin (links open new tabs).
        this.preview = element('iframe', 'editor-preview');
        this.preview.setAttribute('sandbox', 'allow-popups allow-popups-to-escape-sandbox');
        this.preview.setAttribute('referrerpolicy', 'no-referrer');
        this.preview.setAttribute('title', t('editor.preview.label'));
        this.preview.hidden = true;
        this.previewImages = new Map(); // path -> data: URL, '' (none), null (loading)
        // The image preview: fit to the view, or 100 % (a click or the
        // button), read only.
        this.image = element('div', 'editor-image');
        this.image.hidden = true;
        const imageHead = element('div', 'editor-image-head');
        this.imageName = element('span', 'editor-image-name');
        this.imageMeta = element('span', 'panel-meta editor-image-meta');
        this.imageFit = button('button-subtle editor-image-fit', '100 %', () => this.toggleFit());
        this.imageText = button('button-subtle', t('editor.image.asText'), () => this.openAsText());
        this.imageText.title = t('editor.image.asText.title');
        this.mediaDownload = element('a', 'button button-subtle', t('editor.media.download'));
        this.imageReload = button('button-subtle', t('common.reload'), () => this.reload());
        imageHead.append(this.imageName, this.imageMeta, this.imageFit, this.imageText, this.mediaDownload, this.imageReload);
        this.mediaNote = element('p', 'panel-error editor-media-note', t('editor.media.unsupported'));
        this.imageBox = element('div', 'editor-image-box');
        this.image.append(imageHead, this.mediaNote, this.imageBox);
        // A file that cannot be shown (too large, not text): why, in its place.
        this.blockedView = element('div', 'editor-blocked');
        this.blockedView.hidden = true;
        this.blockedName = element('strong', 'editor-blocked-name');
        this.blockedText = element('p', '');
        this.blockedReload = button('button-subtle', t('common.reload'), () => this.reload());
        this.blockedDownload = element('a', 'button button-subtle', t('editor.media.download'));
        this.blockedView.append(this.blockedName, this.blockedText, this.blockedDownload, this.blockedReload);
        this.empty = element('div', 'editor-empty');
        this.empty.append(element('strong', '', t('editor.empty')),
          element('p', '', coarse() ? t('editor.empty.touch') : t('editor.empty.keys', { key })));

        this.status = element('p', 'panel-meta editor-status');
        this.status.setAttribute('role', 'status');
        // The upload's progress: the batch's bytes, the file and 中止.
        this.uploadBox = element('div', 'editor-upload-progress');
        this.uploadBox.hidden = true;
        this.uploadMeter = element('progress', 'editor-upload-meter');
        this.uploadMeter.setAttribute('aria-label', t('editor.upload.short'));
        this.uploadName = element('span', 'editor-upload-name');
        this.uploadAmount = element('span', 'editor-upload-amount');
        this.uploadStop = button('button-subtle', t('editor.upload.cancel'), () => this.uploadAbort?.abort());
        this.uploadBox.append(this.uploadMeter, this.uploadName, this.uploadAmount, this.uploadStop);
        // A sandbox whose files are not the home (its daemon has no SFTP
        // server): recreating it gives the home.
        this.rootNote = element('p', 'panel-meta editor-root-note');
        this.rootNote.hidden = true;

        this.quick = element('div', 'editor-quick');
        this.quick.setAttribute('role', 'dialog');
        this.quick.setAttribute('aria-label', t('editor.open'));
        this.quick.hidden = true;
        this.quickInput = element('input', 'text-input editor-quick-input');
        this.quickInput.type = 'text';
        this.quickInput.placeholder = t('editor.quick.placeholder');
        this.quickInput.autocomplete = 'off';
        this.quickInput.spellcheck = false;
        this.quickInput.setAttribute('autocapitalize', 'off');
        this.quickInput.setAttribute('role', 'combobox');
        this.quickInput.setAttribute('aria-label', t('editor.quick.label'));
        this.quickInput.setAttribute('aria-expanded', 'true');
        this.quickList = element('ul', 'editor-quick-list');
        this.quickList.setAttribute('role', 'listbox');
        this.quickList.id = 'editor-quick-' + Math.random().toString(36).slice(2);
        this.quickInput.setAttribute('aria-controls', this.quickList.id);
        this.quickMeta = element('p', 'panel-meta editor-quick-meta');
        this.quickMeta.setAttribute('role', 'status');
        const quickClose = button('button-subtle', t('common.close'), () => this.closeQuick());
        const quickHead = element('div', 'editor-quick-head');
        quickHead.append(this.quickInput, this.reloadList, quickClose);
        this.quick.append(quickHead, this.quickMeta, this.quickList);
        this.quickInput.addEventListener('input', () => { this.active = 0; this.queueSearch(); });
        this.quickInput.addEventListener('keydown', (event) => this.quickKey(event));

        const body = this.body = element('div', 'editor-body');
        body.dataset.mode = 'text';
        body.append(this.text.box, this.preview, this.image, this.blockedView, this.empty);
        // The folder's entries as a details list (name, modified, size)
        // beside the open file.
        this.list = element('nav', 'editor-list');
        this.list.setAttribute('aria-label', t('editor.dir.label'));
        this.list.id = 'editor-list-' + Math.random().toString(36).slice(2);
        this.listButton.setAttribute('aria-controls', this.list.id);
        const listHead = element('div', 'editor-list-head');
        listHead.setAttribute('aria-hidden', 'true');
        listHead.append(element('span', 'editor-entry-icon'), element('span', 'editor-entry-name', t('editor.dir.name')), element('span', 'editor-entry-time', t('editor.dir.modified')), element('span', 'editor-entry-size', t('editor.dir.size')));
        this.listRows = element('ul', 'editor-list-rows');
        // An empty folder's list takes the keyboard (Ctrl+V pastes into it).
        this.listRows.tabIndex = -1;
        this.uploadFab = button('button-primary editor-upload-fab', t('editor.upload.short'), () => this.uploadInput.click());
        this.uploadFab.title = t('editor.upload');
        this.list.append(listHead, this.listRows, this.uploadFab);
        // A phone's ⋯ menus: a sheet from the bottom (openMenu).
        this.menuBox = element('div', 'editor-menu-backdrop');
        this.menuBox.hidden = true;
        this.menu = element('div', 'editor-menu');
        this.menu.setAttribute('role', 'menu');
        this.menuTitle = element('div', 'editor-menu-title');
        this.menuItems = element('div', 'editor-menu-items');
        this.menu.append(this.menuTitle, this.menuItems);
        this.menuBox.append(this.menu);
        this.menuBox.addEventListener('click', (event) => { if (event.target === this.menuBox) this.closeMenu(true); });
        // A row's menu at a point lets the pointer through (openMenu): a
        // press or the wheel elsewhere closes it.
        this.menuOutside = (event) => { if (!this.menu.contains(event.target)) this.closeMenu(); };
        this.menuBox.addEventListener('keydown', (event) => {
          if (event.key !== 'Escape') return;
          event.preventDefault();
          event.stopPropagation?.();
          this.closeMenu(true);
        });
        // Each folder's scroll position, restored on coming back to it.
        this.listScroll = {};
        this.listRows.addEventListener('scroll', () => { if (!this.listRestore) this.listScroll[this.listShown] = this.listRows.scrollTop; });
        this.list.addEventListener('keydown', (event) => this.listKey(event));
        // The mouse's back and forward buttons go back and forward in the
        // folders, not in the browser.
        this.root.addEventListener('mouseup', (event) => {
          if (event.button !== 3 && event.button !== 4) return;
          event.preventDefault();
          this.go(event.button === 3 ? -1 : 1);
        });
        // Files dropped on the list go into the folder shown, or into the
        // folder whose row they are dropped on.
        const dropDir = (event) => {
          const entry = event.target?.closest?.('.editor-list-row')?.firstChild;
          return entry?.dataset.kind === 'dir' || entry?.dataset.kind === 'link-dir' ? entry.dataset.path : this.dir;
        };
        const files = (event) => [...(event.dataTransfer?.types || [])].includes('Files');
        this.list.addEventListener('dragover', (event) => {
          if (this.dragOver(event, dropDir(event)) || !files(event)) return;
          event.preventDefault();
          const dir = dropDir(event);
          event.dataTransfer.dropEffect = this.writable(dir) ? 'copy' : 'none';
          this.markDrop(this.writable(dir) ? dir : null);
        });
        this.list.addEventListener('dragleave', (event) => { if (!this.list.contains(event.relatedTarget)) this.markDrop(null); });
        this.list.addEventListener('drop', (event) => {
          if (this.dragDrop(event, dropDir(event)) || !files(event)) return;
          event.preventDefault();
          this.markDrop(null);
          // A folder is read through its entry, taken while the event lasts.
          const entries = [...(event.dataTransfer.items || [])].map((i) => i.webkitGetAsEntry?.()).filter(Boolean);
          this.upload(entries.length ? dropped(entries) : [...event.dataTransfer.files].map((file) => ({ path: file.name, file })), dropDir(event));
        });
        const side = element('div', 'editor-side');
        side.append(this.bar, this.conflict, body);
        this.main = element('div', 'editor-main');
        this.main.append(this.list, side, this.quick);
        this.root.append(panelHeader({ key: 'tab.editor' }, this.openButton, this.saveButton, this.closeButton), nav, this.pinBar, this.clipBar, this.rootNote, this.main, this.uploadBox, this.status, this.menuBox);

        // Ctrl+P / Ctrl+S only while this panel shows and has the keyboard
        // (or nothing has it): never from the terminal or another card.
        this.onKey = (event) => {
          if (this.root.hidden || !this.selected() || !(event.ctrlKey || event.metaKey) || event.altKey) return;
          const k = String(event.key || '').toLowerCase();
          if (k !== 'p' && k !== 's') return;
          const at = typeof document !== 'undefined' ? document.activeElement : null;
          if (at && at !== document.body && !this.root.contains(at)) return;
          event.preventDefault();
          event.stopPropagation?.();
          if (k === 'p') this.openQuick();
          else this.save();
        };
        if (typeof document !== 'undefined') document.addEventListener('keydown', this.onKey, true);
        this.narrowQuery = typeof window !== 'undefined' ? window.matchMedia?.('(max-width: 720px)') : null;
        this.onNarrow = () => this.layoutView();
        this.narrowQuery?.addEventListener?.('change', this.onNarrow);
        this.render();
      }

      show() {
        this.root.hidden = false;
        // The search's index is read now, ready for Ctrl+P (as when it opens),
        // once a minute at most: the tab shows again on every switch.
        if (!(Date.now() - this.indexAsked < 60000)) {
          this.indexAsked = Date.now();
          api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/search?q=&refresh=1', { timeoutMs: 70000 }).catch(() => {});
        }
        if (!this.watchTimer) this.watchTimer = setInterval(() => this.watch(), 3000);
        // The folder is read again each time the tab shows (no Refresh).
        if (this.dirs[this.dir]) this.dirs[this.dir].stale = true;
        this.text.ready();
        this.text.refresh();
        this.render();
        if (!coarse()) this.focusTarget().focus();
      }

      // focusTarget is what has the keyboard: the text, the image's
      // button, or the open button.
      focusTarget() {
        if (!this.current) return this.openButton;
        if (this.current.blocked) return this.blockedReload;
        if (this.current.image) return this.current.media ? this.current.img : this.imageFit;
        return this.body.dataset.mode === 'preview' ? this.viewButtons[1] : this.text;
      }

      // layoutView shows the current file's text, preview or both.
      layoutView() {
        const doc = this.current;
        const md = !!doc && !doc.image && !doc.blocked && languageOf(doc.path) === 'markdown';
        const small = narrow();
        let view = md ? savedView() : 'text';
        if (view === 'both' && small) view = 'text';
        this.viewSwitch.hidden = !md;
        this.viewButtons[2].hidden = small;
        for (const b of this.viewButtons) b.setAttribute('aria-pressed', String(b.dataset.mode === view));
        const was = this.body.dataset.mode;
        this.body.dataset.mode = view;
        this.preview.hidden = view === 'text';
        if (view === 'text') this.stopPreview();
        else this.renderPreview();
        if (was !== view) this.text.refresh();
      }

      setView(view) {
        try { localStorage.setItem(viewKey, view); } catch (_) { /* storage unavailable */ }
        this.layoutView();
        if (view === 'text') this.focusText();
      }

      schedulePreview() {
        this.stopPreview();
        this.previewTimer = setTimeout(() => this.renderPreview(), 300);
      }

      stopPreview() {
        if (this.previewTimer) clearTimeout(this.previewTimer);
        this.previewTimer = null;
      }

      // renderPreview puts the current text into the iframe, unless it
      // shows that already (a new srcdoc scrolls it back to the top).
      async renderPreview() {
        this.stopPreview();
        const doc = this.current;
        if (!doc || this.preview.hidden || this.root.hidden) return;
        const MD = await loadMarkdown();
        if (doc !== this.current || this.preview.hidden) return;
        const value = this.text.value;
        const shown = this.previewShown;
        if (shown && shown.doc === doc && shown.value === value && shown.images === this.previewLoaded) return;
        if (shown?.doc !== doc) this.previewImages = new Map();
        this.previewShown = { doc, value, images: this.previewLoaded };
        let body;
        try {
          body = MD ? markdownHTML(MD, value, (href) => this.previewImage(doc.path, href)) : '<p class="alt">' + escapeHTML(t('editor.preview.failed')) + '</p>';
        } catch (error) {
          body = '<p class="alt">' + escapeHTML(t('editor.preview.failed')) + '</p>';
        }
        this.preview.srcdoc = previewPage(body);
      }

      // previewImage gives a Markdown image's src for the preview: a data:
      // URL, of a file next to it once read through the raw route (which
      // the iframe, without this origin, cannot ask itself); '' meanwhile.
      previewImage(from, href) {
        if (/^data:image\/[a-z0-9.+-]+[;,]/i.test(href)) return href;
        const path = relativeTo(from, href);
        if (!path) return '';
        const known = this.previewImages.get(path);
        if (known !== undefined) return known || '';
        if (this.previewImages.size >= maxPreviewImages) return '';
        this.previewImages.set(path, null);
        this.fetchPreviewImage(path, this.previewImages);
        return '';
      }

      async fetchPreviewImage(path, images) {
        let url = '';
        try {
          const res = await fetch('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/raw?path=' + encodeURIComponent(path), { credentials: 'same-origin' });
          const blob = res.ok && /^image\//.test(res.headers.get('content-type') || '') ? await res.blob() : null;
          if (blob && blob.size <= maxPreviewImage) {
            url = await new Promise((resolve) => {
              const reader = new FileReader();
              reader.onload = () => resolve(String(reader.result));
              reader.onerror = () => resolve('');
              reader.readAsDataURL(blob);
            });
          }
        } catch (_) { /* shown as its alt text */ }
        if (images !== this.previewImages) return;
        images.set(path, url.startsWith('data:image/') ? url : '');
        if (url) {
          this.previewLoaded = (this.previewLoaded || 0) + 1;
          this.schedulePreview();
        }
      }

      hide() {
        clearInterval(this.watchTimer);
        this.watchTimer = null;
        this.closeMenu();
        this.stash();
        this.closeQuick(false);
        this.root.hidden = true;
        this.listRestore = true; // a hidden list loses its scroll position
      }

      // unsaved tells whether a file has changes not saved (the page asks
      // before it is left).
      unsaved() { return this.docs.some((d) => this.dirty(d)); }

      dirty(doc) {
        if (doc.image || doc.blocked) return false;
        return doc === this.current && !this.text.hidden ? this.text.differs(doc.content) : doc.value !== doc.content;
      }

      focusText() { if (this.current && !coarse()) this.focusTarget().focus(); }

      // stash keeps the text, the selection and the scroll (CodeMirror:
      // the whole state, with its undo history) in the current document.
      stash() {
        const d = this.current;
        if (!d || this.text.hidden) return;
        this.text.stash(d);
      }

      // setDir shows a folder in the list (shown unless show is false). A
      // move (not Back or Forward) goes into the history.
      setDir(value, { history = true, show = true } = {}) {
        const root = this.rootPath;
        let dir = folderOf(value);
        if (root && root !== '/' && dir !== root && !dir.startsWith(root + '/')) dir = root; // outside what an older daemon serves
        this.dirInput.value = tilde(dir);
        if (show) this.listOpen = true;
        if (dir !== this.dir) {
          if (history) {
            this.back = [...this.back, this.dir].slice(-50);
            this.forward = [];
          }
          this.dir = dir;
          if (this.dirs[dir]) this.dirs[dir].stale = true;
          try { localStorage.setItem(dirKey(this.sandbox.name), dir); } catch (_) { /* storage unavailable */ }
        }
        this.renderList();
      }

      // go moves back (-1) or forward (1) in the history.
      go(step) {
        const from = step < 0 ? this.back : this.forward;
        if (!from.length) return;
        const dir = from.pop();
        (step < 0 ? this.forward : this.back).push(this.dir);
        this.focusEntry = this.dir;
        this.setDir(dir, { history: false });
      }

      // up shows the parent folder, the one left marked.
      up() {
        if (this.upButton.disabled) return;
        this.focusEntry = this.dir;
        this.setDir(dirOf(this.dir));
      }

      // editDir swaps the breadcrumbs for a box to type a path (and back).
      editDir(on, focus = true) {
        if (on === !this.folderForm.hidden) return;
        this.folderForm.hidden = !on;
        this.crumbs.hidden = on;
        if (on) {
          this.dirInput.value = tilde(this.dir);
          this.dirInput.focus();
          this.dirInput.select?.();
        } else if (focus) this.crumbs.lastElementChild?.focus?.();
      }

      // toggleList shows or hides the list (on a phone, the list or the
      // file).
      toggleList(open = !this.listOpen) {
        this.listOpen = open;
        this.renderList();
        if (!narrow()) return;
        if (open) this.entries()[0]?.focus();
        else this.listButton.focus();
      }

      // togglePin pins a folder, or unpins it.
      togglePin(dir) {
        this.pins = this.pins.includes(dir) ? this.pins.filter((p) => p !== dir) : [...this.pins, dir].slice(-maxPins);
        try { localStorage.setItem(pinKey(this.sandbox.name), JSON.stringify(this.pins)); } catch (_) { /* storage unavailable */ }
        this.renderList();
      }

      renderPins() {
        const key = home + '\n' + this.dir + '\n' + this.pins.join('\n');
        if (this.pinsShown === key) return;
        this.pinsShown = key;
        this.pinBar.hidden = !this.pins.length;
        const label = (p) => p === home ? '~' : p === '/' ? '/' : baseName(p);
        this.pinBar.replaceChildren(...this.pins.map((p) => {
          const chip = element('span', 'editor-pin-chip');
          if (p === this.dir) chip.dataset.current = 'true';
          const go = button('editor-pin-go', label(p), () => this.setDir(p));
          go.title = tilde(p);
          const remove = button('editor-pin-remove', '×', () => this.togglePin(p));
          remove.title = t('editor.pin.removeOf', { path: tilde(p) });
          remove.setAttribute('aria-label', remove.title);
          chip.append(go, remove);
          this.dropOn(chip, p);
          return chip;
        }));
        const pinned = this.pins.includes(this.dir);
        this.pinButton.title = t(pinned ? 'editor.pin.remove' : 'editor.pin.add');
        this.pinButton.setAttribute('aria-label', this.pinButton.title);
        this.pinButton.setAttribute('aria-pressed', String(pinned));
      }

      // loadDir reads one folder; the list is drawn again only when it
      // changed, keeping its scroll position.
      async loadDir(dir) {
        const d = this.dirs[dir] || (this.dirs[dir] = {});
        if (d.loading) return;
        d.loading = true;
        const shown = () => JSON.stringify([d.entries, d.truncated, d.total, d.error]);
        const before = shown();
        const drawn = !!d.entries && dir === this.listShown;
        try {
          const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/dir?path=' + encodeURIComponent(dir), { timeoutMs: 70000 });
          Object.assign(d, dirEntries(data), { error: '', stale: false });
        } catch (error) {
          Object.assign(d, { error: error.message || t('editor.dir.failed'), stale: false });
        } finally {
          d.loading = false;
        }
        if (this.dirs[dir] !== d || dir !== this.dir || shown() === before) return;
        const top = this.listRows.scrollTop;
        this.renderList();
        if (drawn) this.listRows.scrollTop = top;
      }

      // showDir shows a folder (a path printed in the terminal) in the list.
      showDir(path) { this.setDir(path); }

      // entries are the list's rows that can be focused (not notes, not
      // disabled entries).
      entries() { return [...this.listRows.children].map((li) => li.children[0]).filter((b) => b?.dataset?.path && !b.disabled); }

      // listKey: arrows move between the rows; Backspace or Alt+↑ goes up,
      // Alt+← and Alt+→ back and forward; Ctrl+V (⌘V) puts what is held in
      // the folder shown, Esc lets go of it.
      listKey(event) {
        const k = event.key;
        if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && String(k).toLowerCase() === 'v' && this.clip) this.paste();
        else if (k === 'Escape' && this.clip) this.setClip(null);
        else if (event.altKey && (k === 'ArrowLeft' || k === 'ArrowRight')) this.go(k === 'ArrowLeft' ? -1 : 1);
        else if ((event.altKey && k === 'ArrowUp') || (k === 'Backspace' && !event.altKey)) this.up();
        else if (!event.altKey && (k === 'ArrowDown' || k === 'ArrowUp' || k === 'Home' || k === 'End')) {
          const rows = this.entries();
          if (!rows.length) return;
          const at = rows.indexOf(typeof document !== 'undefined' ? document.activeElement : null);
          const next = k === 'Home' ? 0 : k === 'End' ? rows.length - 1 : at < 0 ? 0 : Math.min(Math.max(at + (k === 'ArrowDown' ? 1 : -1), 0), rows.length - 1);
          rows[next].focus();
          rows[next].scrollIntoView?.({ block: 'nearest' });
        } else return;
        event.preventDefault();
      }

      renderCrumbs() {
        const key = home + '\n' + this.dir;
        if (this.crumbsShown === key) return;
        this.crumbsShown = key;
        const inHome = this.dir === home || this.dir.startsWith(home + '/');
        const parts = [[inHome ? '~' : '/', inHome ? home : '/']];
        let cur = inHome ? home : '';
        for (const name of (inHome ? this.dir.slice(home.length) : this.dir).split('/').filter(Boolean)) parts.push([name, cur += '/' + name]);
        this.crumbs.replaceChildren(...parts.flatMap(([label, p], i) => {
          const b = button('editor-crumb', label, () => this.setDir(p));
          b.title = tilde(p);
          this.dropOn(b, p);
          if (i === parts.length - 1) b.setAttribute('aria-current', 'location');
          return i ? [element('span', 'editor-crumb-sep', '›'), b] : [b];
        }));
        this.crumbs.scrollLeft = this.crumbs.scrollWidth || 0;
      }

      renderList() {
        this.main.dataset.list = this.listOpen ? 'open' : 'closed';
        this.listButton.setAttribute('aria-expanded', String(this.listOpen));
        this.list.hidden = !this.listOpen;
        this.backButton.disabled = !this.back.length;
        this.forwardButton.disabled = !this.forward.length;
        this.upButton.disabled = this.dir === '/' || this.dir === this.rootPath;
        this.uploadButton.disabled = !this.writable(this.dir);
        this.uploadFab.hidden = this.uploadButton.disabled;
        this.uploadButton.title = t(this.uploadButton.disabled ? 'error.editor_read_only' : 'editor.upload');
        this.newButton.disabled = this.uploadButton.disabled;
        this.newButton.title = t(this.newButton.disabled ? 'error.editor_read_only' : 'editor.new');
        this.renderCrumbs();
        this.renderPins();
        this.renderClip();
        if (!this.listOpen || this.root.hidden) { this.listRestore = true; return; }
        const dir = this.dir;
        if (!this.dirs[dir] || this.dirs[dir].stale) this.loadDir(dir);
        const shown = this.dirs[dir];
        const at = typeof document !== 'undefined' ? document.activeElement : null;
        const focused = at && this.listRows.contains(at) ? at.dataset?.path : undefined;
        let rows;
        if (shown.error) rows = [this.listNote(shown.error, () => { delete this.dirs[dir]; this.renderList(); })];
        else if (!shown.entries) rows = [this.listNote(t('common.loading'))];
        else {
          rows = shown.entries.map((e) => this.listRow(e, join(dir, e.name)));
          if (!rows.length) rows.push(this.listNote(t('editor.dir.empty')));
          if (shown.truncated) rows.push(this.listNote(t('editor.dir.truncated', { shown: shown.entries.length, total: shown.total, key: (mac() ? '⌘' : 'Ctrl+') + 'P' })));
        }
        if (this.listShown !== dir) { this.listShown = dir; this.listRestore = true; }
        this.listRows.replaceChildren(...rows);
        const restore = this.listRestore && !!shown.entries;
        if (restore) { this.listRows.scrollTop = this.listScroll[dir] || 0; this.listRestore = false; }
        const find = (p) => this.entries().find((b) => b.dataset.path === p);
        if (focused !== undefined) find(focused)?.focus();
        if (this.focusEntry && (shown.entries || shown.error)) {
          const row = find(this.focusEntry);
          this.focusEntry = null;
          row?.scrollIntoView?.({ block: 'nearest' });
          if (row && !coarse()) row.focus();
        }
        if (this.focusFirst && (shown.entries || shown.error)) {
          this.focusFirst = false;
          (this.entries()[0] || this.listRows).focus();
        }
        if (this.current && shown.entries && !(restore && this.listScroll[dir])) find(this.current.path)?.scrollIntoView?.({ block: 'nearest' });
      }

      // writable: with the root at /, files change only in the home (the
      // server judges links).
      writable(dir) { return this.rootPath !== '/' || dir === home || dir.startsWith(home + '/'); }

      downloadURL(p) { return '/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/download?path=' + encodeURIComponent(p); }

      // markDrop marks where dropped files would go: the list (the folder
      // shown) or a folder's row; null clears it.
      markDrop(dir) {
        this.list.classList.toggle('editor-drop', dir === this.dir);
        for (const b of this.entries()) b.classList.toggle('editor-drop', !!dir && dir !== this.dir && b.dataset.path === dir);
      }

      // dragOver and dragDrop take a row dragged in this list (not files
      // from elsewhere) into dir: moved, or copied with Ctrl or Alt held
      // (Windows' Ctrl, the Mac's Option). el is the target to mark (else
      // the list's rows, markDrop). They answer whether it was such a drag.
      dragged(event) { return !!this.dragging && [...(event.dataTransfer?.types || [])].includes(dragType); }

      dragOver(event, dir, el) {
        if (!this.dragged(event)) return false;
        event.preventDefault();
        const op = event.ctrlKey || event.altKey ? 'copy' : 'move';
        const ok = !this.pasteRefusal(dir, { op, path: this.dragging });
        event.dataTransfer.dropEffect = ok ? op : 'none';
        if (el) el.classList.toggle('editor-drop', ok);
        else this.markDrop(ok ? dir : null);
        return true;
      }

      dragDrop(event, dir, el) {
        if (!this.dragged(event)) return false;
        event.preventDefault();
        if (el) el.classList.remove('editor-drop');
        else this.markDrop(null);
        const p = this.dragging;
        this.dragging = null;
        this.transfer(event.ctrlKey || event.altKey ? 'copy' : 'move', p, dir);
        return true;
      }

      // dropOn makes el (a breadcrumb, a pin) take a dragged row into dir.
      dropOn(el, dir) {
        el.addEventListener('dragover', (event) => this.dragOver(event, dir, el));
        el.addEventListener('dragleave', () => el.classList.remove('editor-drop'));
        el.addEventListener('drop', (event) => this.dragDrop(event, dir, el));
      }

      // upload writes items ({path: relative, with /; file}, or a promise
      // of them) into dir, one after the other; a batch waits for the one
      // before.
      upload(items, dir) {
        this.uploads = (this.uploads || Promise.resolve()).then(() => this.uploadBatch(items, dir)).catch((error) => { this.status.textContent = error.message; }).finally(() => { this.uploadBox.hidden = true; });
      }

      // showUpload shows the batch's progress ({n, count, name, sent,
      // total}), or null while it is read and checked.
      showUpload(p) {
        this.uploadBox.hidden = false;
        this.uploadStop.hidden = !p;
        if (!p) {
          this.uploadMeter.removeAttribute('value');
          this.uploadName.textContent = t('editor.upload.preparing');
          this.uploadAmount.textContent = '';
          return;
        }
        this.uploadMeter.max = p.total || 1;
        this.uploadMeter.value = p.sent;
        this.uploadName.textContent = t('editor.upload.progress', p);
        this.uploadAmount.textContent = t('editor.upload.amount', { sent: sizeText(p.sent), total: sizeText(p.total), percent: p.total ? Math.floor(p.sent * 100 / p.total) : 0 });
      }

      // uploadBatch replaces what is already there, as the server tells
      // it, only once the owner agrees: a file of the same name, or a
      // folder whose files come again (the server refuses a name that
      // appeared since).
      async uploadBatch(items, dir) {
        this.showUpload(null);
        items = await items;
        if (!items.length) return;
        if (!this.writable(dir)) { this.status.textContent = t('error.editor_read_only'); return; }
        const top = (item) => item.path.split('/')[0];
        const there = new Set();
        for (const name of new Set(items.map(top))) {
          try {
            await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/stat?path=' + encodeURIComponent(join(dir, name)));
            there.add(name);
          } catch (error) {
            if (error.status !== 404) throw error;
          }
        }
        const taken = [...there].map((n) => items.some((i) => i.path.startsWith(n + '/')) ? n + '/' : n);
        if (taken.length && !await askConfirm(t('editor.upload.replace', { count: taken.length, names: taken.slice(0, 5).join(', ') + (taken.length > 5 ? ', …' : '') }), { ok: t('editor.upload.replaceOk'), danger: true })) return;
        const failed = [];
        const total = items.reduce((n, item) => n + item.file.size, 0);
        const abort = this.uploadAbort = new AbortController();
        let done = 0, uploaded = 0;
        for (const [i, item] of items.entries()) {
          if (abort.signal.aborted) break; // 中止 between two files
          const show = (sent) => this.showUpload({ name: item.path, n: i + 1, count: items.length, sent: done + sent, total });
          show(0);
          try {
            await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/upload?path=' + encodeURIComponent(join(dir, item.path)) + (there.has(top(item)) ? '&replace=1' : ''),
              { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: item.file, timeoutMs: 24 * 3600 * 1000, signal: abort.signal, onUploadProgress: show });
            uploaded++;
          } catch (error) {
            if (abort.signal.aborted) break;
            failed.push(item.path + ': ' + error.message);
          }
          done += item.file.size;
        }
        if (this.dirs[dir]) this.dirs[dir].stale = true;
        this.renderList();
        this.status.textContent = abort.signal.aborted
          ? t('editor.upload.cancelled', { uploaded, count: items.length })
          : failed.length
            ? t('editor.upload.failed', { failed: failed.length, count: items.length, error: failed[0] })
            : t('editor.upload.done', { count: items.length, dir: tilde(dir) });
      }

      // askName asks for a name in the confirm dialog (Enter answers it):
      // the name typed, or null. A file's name is selected without its
      // extension.
      async askName(text, value, ok) {
        const input = element('input', 'text-input');
        input.type = 'text';
        input.value = value;
        input.autocomplete = 'off';
        input.spellcheck = false;
        input.setAttribute('aria-label', text);
        input.addEventListener('keydown', (event) => {
          if (event.key !== 'Enter' || event.isComposing) return;
          event.preventDefault();
          document.getElementById('confirm-ok')?.click();
        });
        const answer = askConfirm(text, { ok, details: input });
        input.focus();
        const dot = value.lastIndexOf('.');
        input.setSelectionRange(0, dot > 0 ? dot : value.length);
        if (!await answer) return null;
        const name = input.value.trim();
        // One name in the folder: no path, not . or .. (the server takes
        // any path, so the page keeps to its folder).
        if (!name || name === '.' || name === '..' || name.includes('/')) {
          this.status.textContent = t('editor.name.invalid');
          return null;
        }
        return name;
      }

      // editorChange asks the server to make a folder, delete or rename,
      // waiting as long as it takes (a folder such as node_modules is
      // deleted one entry at a time, and the server goes on regardless).
      editorChange(what, p, to = '') {
        return api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/' + what + '?path=' + encodeURIComponent(p) + (to ? '&to=' + encodeURIComponent(to) : ''), { method: 'POST', timeoutMs: 24 * 3600 * 1000 });
      }

      // openUnder is the open files at p or under it; changing p is refused
      // while one has unsaved changes.
      openUnder(p) { return this.docs.filter((d) => d.path === p || d.path.startsWith(p + '/')); }

      // busy refuses a change while another runs (a big folder's delete
      // takes minutes), saying which.
      busy() {
        if (!this.changing) return false;
        this.status.textContent = t('editor.busy', { name: this.changing });
        return true;
      }

      unsavedUnder(p) {
        if (!this.openUnder(p).some((d) => this.dirty(d))) return false;
        this.status.textContent = t('editor.unsavedUnder', { name: baseName(p) });
        return true;
      }

      // changed refreshes the folder and moves (to) or drops (to null) the
      // pins and what is held at p or under it.
      changed(dir, p, to) {
        const under = (x) => x === p || x.startsWith(p + '/');
        if (this.clip && under(this.clip.path)) this.clip = to ? { ...this.clip, path: to + this.clip.path.slice(p.length) } : null;
        if (this.pins.some(under)) {
          this.pins = this.pins.flatMap((x) => !under(x) ? [x] : to ? [to + x.slice(p.length)] : []);
          try { localStorage.setItem(pinKey(this.sandbox.name), JSON.stringify(this.pins)); } catch (_) { /* storage unavailable */ }
        }
        if (this.dirs[dir]) this.dirs[dir].stale = true;
        this.renderList();
      }

      // create makes a file (opened) or a folder in the folder shown.
      async create(folder) {
        if (this.busy()) return;
        const dir = this.dir;
        const name = await this.askName(t(folder ? 'editor.new.folderPrompt' : 'editor.new.filePrompt', { dir: tilde(dir) }), '', t('editor.new.create'));
        if (name === null) return;
        const p = join(dir, name);
        this.changing = name;
        try {
          if (folder) await this.editorChange('mkdir', p);
          else await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/upload?path=' + encodeURIComponent(p), { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: '' });
        } catch (error) {
          this.status.textContent = error.message;
          return;
        } finally {
          this.changing = null;
        }
        this.changed(dir, p, p);
        this.status.textContent = t('editor.new.done', { name });
        if (!folder) this.open(p);
      }

      // rename gives p another name in its folder; its open files close
      // (the shown one opens again under the new name).
      async rename(p) {
        if (this.busy() || this.unsavedUnder(p)) return;
        const name = await this.askName(t('editor.rename.prompt', { name: baseName(p) }), baseName(p), t('editor.rename'));
        if (name === null || name === baseName(p)) return;
        const to = join(dirOf(p), name);
        this.changing = baseName(p);
        try {
          await this.editorChange('rename', p, to);
        } catch (error) {
          this.status.textContent = error.message;
          return;
        } finally {
          this.changing = null;
        }
        await this.moved(p, to);
        this.status.textContent = t('editor.rename.done', { name: baseName(p), to: name });
      }

      // moved follows p's move or rename to to: its open files close (the
      // one shown opens again there, the list staying where it is), pins
      // and what is held follow.
      async moved(p, to) {
        const open = this.openUnder(p);
        const again = open.includes(this.current) ? to + this.current.path.slice(p.length) : null;
        // A phone stays in the list it was in (showing a file closes it).
        const listed = this.listOpen;
        for (const doc of open) await this.closeDoc(doc);
        if (again) await this.open(again, null, true);
        this.listOpen = listed;
        this.changed(dirOf(p), p, to);
      }

      // setClip holds p to move or copy (op) until it is put somewhere,
      // or lets go of it (op null).
      setClip(op, p) {
        this.clip = op ? { op, path: p } : null;
        this.renderClip();
      }

      renderClip() {
        const clip = this.clip;
        this.clipBar.hidden = !clip;
        if (!clip) return;
        const move = clip.op === 'move';
        this.clipText.textContent = t(move ? 'editor.clip.move' : 'editor.clip.copy', { name: baseName(clip.path) });
        this.clipHere.textContent = t(move ? 'editor.clip.moveHere' : 'editor.clip.copyHere');
        const why = this.pasteRefusal(this.dir, clip);
        this.clipHere.disabled = !!why;
        this.clipHere.title = why;
      }

      // pasteRefusal says why clip ({op, path}) cannot go into dir, '' when
      // it can: not into itself, a move not out of or into where nothing
      // changes, nor to where it is.
      pasteRefusal(dir, clip) {
        const p = clip.path;
        if (dir === p || dir.startsWith(p + '/')) return t('error.editor_into_itself');
        if (!this.writable(dir) || (clip.op === 'move' && !this.writable(dirOf(p)))) return t('error.editor_read_only');
        if (clip.op === 'move' && dir === dirOf(p)) return t('editor.move.same', { name: baseName(p) });
        return '';
      }

      paste() {
        if (this.clip) this.transfer(this.clip.op, this.clip.path, this.dir);
      }

      // transfer moves or copies (op) p into dir. A move is a rename there,
      // never over another name, and the status offers to move it back; a
      // copy of a name taken there gets " (2)" (the server's), and stays
      // held to be put elsewhere too, as a file explorer's.
      async transfer(op, p, dir) {
        if (this.busy() || (op === 'move' && this.unsavedUnder(p))) return;
        const why = this.pasteRefusal(dir, { op, path: p });
        if (why) { this.status.textContent = why; return; }
        const name = baseName(p);
        this.changing = name;
        this.status.textContent = t(op === 'move' ? 'editor.move.progress' : 'editor.copy.progress', { name });
        let res;
        try {
          res = await this.editorChange(op === 'move' ? 'rename' : 'copy', p, join(dir, name));
        } catch (error) {
          this.status.textContent = error.message;
          // A copy that failed midway leaves what it copied: list it.
          if (op === 'copy' && this.dirs[dir]) { this.dirs[dir].stale = true; this.renderList(); }
          return;
        } finally {
          this.changing = null;
        }
        const to = typeof res?.path === 'string' && res.path.startsWith('/') ? res.path : join(dir, name);
        if (this.dirs[dir]) this.dirs[dir].stale = true;
        if (op === 'copy') {
          this.renderList();
          this.status.textContent = t('editor.copy.done', { name, path: tilde(to) });
          return;
        }
        if (this.clip?.path === p) this.clip = null;
        await this.moved(p, to);
        this.status.replaceChildren(element('span', '', t('editor.move.done', { name, dir: tilde(dir) }) + ' '),
          button('button-subtle editor-undo', t('editor.undo'), () => this.transfer('move', to, dirOf(p))));
      }

      // copyPath puts p on the clipboard (shown when the browser refuses,
      // to copy by hand).
      async copyPath(p) {
        try {
          await navigator.clipboard.writeText(p);
          this.status.textContent = t('editor.path.copied', { path: p });
        } catch (_) {
          this.status.textContent = t('editor.path.copyFailed', { path: p });
        }
      }

      // remove deletes p, a folder with what is in it, once confirmed.
      async remove(p, folder) {
        if (this.busy() || this.unsavedUnder(p)) return;
        const name = baseName(p);
        if (!await askConfirm(t(folder ? 'editor.delete.folderConfirm' : 'editor.delete.confirm', { name }), { ok: t('editor.delete'), danger: true })) return;
        this.changing = name;
        this.status.textContent = t('editor.delete.progress', { name });
        try {
          await this.editorChange('delete', p);
        } catch (error) {
          this.status.textContent = error.message;
          return;
        } finally {
          this.changing = null;
        }
        const listed = this.listOpen;
        for (const doc of this.openUnder(p)) await this.closeDoc(doc);
        this.listOpen = listed;
        this.changed(dirOf(p), p, null);
        this.status.textContent = t('editor.delete.done', { name });
      }

      // openMenu shows items ({label, run, disabled} or {label, href,
      // download}) as a sheet from the bottom, or with at ({x, y}: a PC's
      // right click, the new button) as a small menu there; a tap or click
      // outside or Esc closes it, giving the keyboard back to opener.
      openMenu(title, items, opener, at = null) {
        this.closeMenu();
        this.menuTitle.textContent = title;
        this.menuItems.replaceChildren(...[...items, { label: t('common.close') }].map((item) => {
          const b = item.href ? element('a', 'button button-subtle editor-menu-item', item.label) : button('button-subtle editor-menu-item', item.label, () => {});
          if (item.href) {
            b.href = item.href;
            b.download = item.download;
          }
          b.disabled = !!item.disabled;
          b.setAttribute('role', 'menuitem');
          b.addEventListener('click', () => {
            this.closeMenu(!item.run);
            item.run?.();
          });
          return b;
        }));
        this.menuOpener = opener;
        // The row it is for stays marked while it is open.
        this.menuRow = opener.closest('.editor-list-row');
        this.menuRow?.classList.add('editor-menu-for');
        // A row's (data-at row) lets other rows hover and open their own
        // with a right click.
        if (at) this.menuBox.dataset.at = this.menuRow ? 'row' : 'point';
        else delete this.menuBox.dataset.at;
        if (at && this.menuRow && typeof document !== 'undefined') for (const n of ['pointerdown', 'wheel']) document.addEventListener(n, this.menuOutside, true);
        this.menu.style.left = this.menu.style.top = '';
        this.menuBox.hidden = false;
        if (at) {
          // Inside the window, as a browser places its own.
          const r = this.menu.getBoundingClientRect();
          this.menu.style.left = Math.max(4, Math.min(at.x, window.innerWidth - r.width - 4)) + 'px';
          this.menu.style.top = Math.max(4, Math.min(at.y, window.innerHeight - r.height - 4)) + 'px';
        }
        this.menuItems.children[0]?.disabled ? this.menuItems.children[1]?.focus() : this.menuItems.children[0]?.focus();
      }

      closeMenu(refocus = false) {
        if (this.menuBox.hidden) return;
        this.menuBox.hidden = true;
        this.menuRow?.classList.remove('editor-menu-for');
        if (typeof document !== 'undefined') for (const n of ['pointerdown', 'wheel']) document.removeEventListener(n, this.menuOutside, true);
        if (refocus) this.menuOpener?.focus();
      }

      listNote(text, retry) {
        const li = element('li', 'editor-list-note', text);
        if (retry) li.append(button('button-subtle', t('common.reload'), retry));
        return li;
      }

      listRow(e, p) {
        const li = element('li', 'editor-list-row');
        const row = element('button', 'editor-entry');
        row.type = 'button';
        row.dataset.path = p;
        row.dataset.kind = e.kind === 'symlink' ? 'link-' + (e.to || 'none') : e.kind;
        if (e.heavy) row.dataset.heavy = 'true';
        const folder = e.kind === 'dir' || e.to === 'dir';
        const file = e.kind === 'file' || e.to === 'file';
        const icon = element('span', 'editor-entry-icon');
        icon.setAttribute('aria-hidden', 'true');
        row.append(icon, element('span', 'editor-entry-name', e.name),
          element('span', 'editor-entry-time', e.mtime ? stampText(e.mtime) : ''),
          element('span', 'editor-entry-size', file ? sizeText(e.size) : ''));
        let title = p;
        if (e.kind === 'symlink') title += t(folder ? 'editor.dir.dirLink' : file ? 'editor.dir.link' : 'editor.dir.brokenLink');
        if (folder) {
          if (e.heavy) title += t('editor.dir.heavy');
          row.addEventListener('click', () => {
            this.focusFirst = !coarse();
            this.setDir(p);
          });
        } else if (file) {
          if (this.current?.path === p) row.setAttribute('aria-current', 'true');
          row.addEventListener('click', () => this.open(p));
        } else {
          row.disabled = true;
          if (e.kind !== 'symlink') title += t('editor.dir.notFile');
        }
        row.title = title;
        li.append(row);
        // Renaming and deleting change the folder it is in (with the root
        // at /, only in the home); a link is renamed or deleted itself.
        const changes = this.writable(dirOf(p));
        // A link is moved or copied as a link.
        const copyable = file || folder || e.kind === 'symlink';
        const items = () => [
          ...file || folder ? [
            { label: t('editor.menu.open'), run: () => row.click() },
            { label: t(folder ? 'editor.menu.zip' : 'editor.media.download'), href: this.downloadURL(p), download: folder ? e.name + '.zip' : e.name },
            ...folder ? [{ label: t(this.pins.includes(p) ? 'editor.pin.remove' : 'editor.pin.add'), run: () => this.togglePin(p) }] : []
          ] : [],
          ...copyable ? [
            { label: t('editor.menu.move'), run: () => this.setClip('move', p), disabled: !changes },
            { label: t('editor.menu.copy'), run: () => this.setClip('copy', p) }
          ] : [],
          { label: t('editor.rename'), run: () => this.rename(p), disabled: !changes },
          { label: t('editor.delete'), run: () => this.remove(p, e.kind === 'dir'), disabled: !changes },
          { label: t('editor.menu.copyPath'), run: () => this.copyPath(p) }
        ];
        // A PC's right click (or the menu key) opens the menu where it is.
        li.addEventListener('contextmenu', (event) => {
          event.preventDefault();
          const r = row.getBoundingClientRect();
          this.openMenu(e.name, items(), row, coarse() ? null : event.clientX || event.clientY ? { x: event.clientX, y: event.clientY } : { x: r.left + 24, y: r.bottom });
        });
        row.addEventListener('keydown', (event) => {
          const mod = (event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey;
          const k = String(event.key || '').toLowerCase();
          if (mod && k === 'c' && copyable) this.setClip('copy', p);
          else if (mod && k === 'x' && copyable && changes) this.setClip('move', p);
          else if (changes && event.key === 'F2') this.rename(p);
          else if (changes && event.key === 'Delete') this.remove(p, e.kind === 'dir');
          else return;
          event.preventDefault();
        });
        // A PC drags it onto a folder: a row, a breadcrumb, a pin.
        if (copyable && !coarse()) {
          li.draggable = true;
          li.addEventListener('dragstart', (event) => {
            this.dragging = p;
            event.dataTransfer.setData(dragType, p);
            event.dataTransfer.effectAllowed = changes ? 'copyMove' : 'copy';
          });
          li.addEventListener('dragend', () => { this.dragging = null; this.markDrop(null); });
        }
        if (file || folder) {
          const down = element('a', 'editor-download');
          down.href = this.downloadURL(p);
          down.download = folder ? e.name + '.zip' : e.name;
          down.title = t(folder ? 'editor.downloadZipOf' : 'editor.downloadOf', { name: e.name });
          down.setAttribute('aria-label', down.title);
          li.append(down);
        }
        // On a phone the row's buttons are in its menu instead.
        const more = button('editor-more', '⋯', () => this.openMenu(e.name, items(), more));
        more.title = t('editor.menu.of', { name: e.name });
        more.setAttribute('aria-label', more.title);
        more.setAttribute('aria-haspopup', 'menu');
        li.append(more);
        if (folder) {
          const pinned = this.pins.includes(p);
          const star = button('editor-pin', '', () => this.togglePin(p));
          star.title = t(pinned ? 'editor.pin.removeOf' : 'editor.pin.addOf', { path: tilde(p) });
          star.setAttribute('aria-label', star.title);
          star.setAttribute('aria-pressed', String(pinned));
          li.append(star);
        }
        return li;
      }

      // search asks the server for the query's matches. refresh 1 has it
      // read the index again (the search opens; the previous index answers
      // meanwhile, as in VS Code), 2 also waits for that (Refresh the list).
      async search(refresh = 0) {
        clearTimeout(this.searchTimer);
        this.searchTimer = null;
        // One at a time: the latest query follows, with the most asked of it.
        if (this.searching) { this.followWith(refresh); return; }
        const fresh = refresh === 2;
        const query = this.quickInput.value.trim();
        const seq = ++this.seq;
        this.searching = seq;
        if (fresh) this.status.textContent = t('editor.list.loading');
        if (!this.found) this.quickMeta.textContent = t('editor.list.loading');
        try {
          const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/search?q=' + encodeURIComponent(query) + (refresh ? '&refresh=' + (fresh ? 'wait' : '1') : ''), { timeoutMs: 70000 });
          if (seq !== this.seq) return;
          this.searching = 0;
          const results = (Array.isArray(data.results) ? data.results : []).filter((r) => r && typeof r.path === 'string').map((r) => ({ path: r.path, dir: r.dir === true }));
          const count = (n) => Number.isFinite(n) ? n : 0;
          if (this.found?.query !== query) this.active = 0; // the choice was in another list
          this.found = { query, results, total: count(data.total), entries: count(data.entries), truncated: data.truncated === true, via: data.via === 'sftp' ? 'sftp' : 'find' };
          if (fresh) this.status.textContent = t('editor.list.count', { count: this.found.entries });
        } catch (error) {
          if (seq !== this.seq) return;
          this.searching = 0;
          if (this.searchFollow()) return;
          this.pickWhenFound = false;
          this.quickMeta.textContent = error.message;
          if (fresh) this.status.textContent = error.message;
          return;
        }
        this.searchFollow();
        if (this.quick.hidden) return;
        this.renderQuick();
        if (this.pickWhenFound && query === this.quickInput.value.trim()) {
          this.pickWhenFound = false;
          if (this.matches.length) this.pick(this.active);
        }
      }

      // followWith asks for one more search once the one on its way is
      // done, with what both ask (read again, wait): refresh as search's.
      followWith(refresh) {
        const a = this.searchAgain;
        const reads = refresh >= 1 || a?.reads;
        const waits = refresh === 2 || a?.waits;
        this.searchAgain = { reads, waits };
      }

      // searchFollow sends the search asked while one was on its way, and
      // tells whether it did.
      searchFollow() {
        const again = this.searchAgain;
        this.searchAgain = null;
        if (!again || this.quick.hidden && !(again.reads && again.waits)) return false; // Refresh goes on without the box
        this.search(again.reads ? (again.waits ? 2 : 1) : 0);
        return true;
      }

      // queueSearch searches once typing pauses.
      queueSearch() {
        this.pickWhenFound = false;
        clearTimeout(this.searchTimer);
        if (!this.quickInput.value.trim()) { this.renderQuick(); return; }
        this.searchTimer = setTimeout(() => this.search(0), 80);
      }

      openQuick() {
        if (this.root.hidden) return;
        this.stash();
        this.quick.hidden = false;
        this.quickInput.value = '';
        this.found = null; // the last session's answers are not this one's
        this.active = 0;
        this.pickWhenFound = false;
        this.quickInput.focus();
        this.renderQuick();
        this.search(1);
      }

      closeQuick(focus = true) {
        if (this.quick.hidden) return;
        this.quick.hidden = true;
        if (focus) this.current && !coarse() ? this.focusTarget().focus() : this.openButton.focus();
      }

      // renderQuick lists the matches of what is typed, or with nothing
      // typed the files opened lately.
      renderQuick() {
        const query = this.quickInput.value.trim();
        const found = this.found;
        if (!query) this.matches = this.recent.slice(0, 50).map((path) => ({ path, dir: false }));
        else if (found && found.query === query) this.matches = found.results;
        else return;
        if (this.active >= this.matches.length) this.active = Math.max(0, this.matches.length - 1);
        let where = '';
        if (found) {
          where = t(found.truncated ? 'editor.list.truncated' : 'editor.list.files', { count: found.entries }) + (found.via === 'sftp' ? t('editor.list.sftp') : '');
          if (query && found.total > this.matches.length) where = t('editor.list.more', { shown: this.matches.length, total: found.total }) + ' · ' + where;
        }
        this.quickMeta.textContent = query && !this.matches.length ? t('editor.list.none', { where }) : [!query && this.matches.length ? t('editor.list.recent') : '', where].filter(Boolean).join(' · ');
        this.quickList.replaceChildren(...this.matches.map((m, i) => {
          const li = element('li', 'editor-quick-item');
          li.setAttribute('role', 'option');
          li.setAttribute('aria-selected', String(i === this.active));
          li.id = this.quickList.id + '-' + i;
          if (m.dir) li.dataset.dir = 'true';
          const text = tilde(m.path) + (m.dir ? '/' : '');
          const marked = marks(query, text);
          let run = '';
          let on = false;
          const flush = () => { if (run) li.append(on ? element('mark', '', run) : element('span', '', run)); run = ''; };
          for (let j = 0; j < text.length; j++) {
            if (marked.has(j) !== on) { flush(); on = !on; }
            run += text[j];
          }
          flush();
          li.addEventListener('click', () => this.pick(i));
          return li;
        }));
        if (this.matches.length) this.quickInput.setAttribute('aria-activedescendant', this.quickList.id + '-' + this.active);
        else this.quickInput.removeAttribute('aria-activedescendant');
      }

      quickKey(event) {
        const n = this.matches.length;
        if (event.key === 'Escape') {
          event.preventDefault();
          event.stopPropagation?.();
          this.closeQuick();
        } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
          event.preventDefault();
          const query = this.quickInput.value.trim();
          if (!n || (query && this.found?.query !== query)) return; // the list shown is an older query's
          this.active = (this.active + (event.key === 'ArrowDown' ? 1 : n - 1)) % n;
          this.renderQuick();
          this.quickList.children[this.active]?.scrollIntoView?.({ block: 'nearest' });
        } else if (event.key === 'Enter' && !event.isComposing) {
          event.preventDefault();
          // Typed faster than the answer: pick from the answer to come.
          const query = this.quickInput.value.trim();
          if (query && this.found?.query !== query) {
            this.pickWhenFound = true;
            if (!this.searchTimer && !this.searching) this.search(0); // none on the way (one failed)
          }
          else if (n) this.pick(this.active);
        }
      }

      pick(i) {
        const m = this.matches[i];
        if (!m) return;
        this.closeQuick(false);
        if (!m.dir) { this.open(m.path); return; }
        // A folder shows in the list, the keyboard on its first entry.
        this.focusFirst = !coarse();
        this.setDir(m.path);
      }

      // open opens path as a tab: an image by its name, else as text, and
      // as an image when the server says it is not text. at ({line, col},
      // 1-based) puts the cursor there in a text.
      async open(path, at, stay = false) {
        // From elsewhere (the search, the terminal): the list shows its
        // folder, unless stay (a file opened again after a move).
        if (!stay && dirOf(path) !== this.dir) this.setDir(dirOf(path), { show: false });
        const go = (doc) => { if (at && !doc.image && !doc.blocked) this.text.goto(at.line, at.col || 1); };
        const known = this.docs.find((d) => d.path === path);
        if (known) { this.switchTo(known); go(known); return; }
        this.status.textContent = t('editor.opening', { path: tilde(path) });
        try {
          let doc;
          try {
            doc = await this.openAny(path);
          } catch (error) {
            // Too large, not text, not readable: a tab that says why.
            if (!(error.status === 413 || error.status === 415 || error.status === 403 || error.blocked)) throw error;
            doc = { path, blocked: error.message, downloadable: error.status !== 403, size: this.dirs[dirOf(path)]?.entries?.find((e) => e.name === baseName(path))?.size || 0, content: '', value: '', version: '', eol: '\n', start: 0, end: 0, scroll: 0 };
          }
          const again = this.docs.find((d) => d.path === doc.path);
          if (again) { this.switchTo(again); go(again); return; }
          this.docs.push(doc);
          this.switchTo(doc);
          go(doc);
          // Keep a few open: the saved ones used longest ago go.
          const unused = (d) => { const i = this.recent.indexOf(d.path); return i < 0 ? Infinity : i; };
          const saved = this.docs.filter((d) => d !== doc && !this.dirty(d)).sort((a, b) => unused(b) - unused(a));
          while (this.docs.length > maxTabs && saved.length) dropMedia(this.docs.splice(this.docs.indexOf(saved.shift()), 1)[0]);
          this.renderTabs();
          this.status.textContent = doc.blocked ? tilde(doc.path) : tilde(doc.path) + (doc.media ? t('editor.media.readOnly') : doc.image ? t('editor.image.readOnly') : doc.readOnly ? t('editor.outsideHome') : '');
        } catch (error) {
          this.status.textContent = tilde(path) + ': ' + error.message;
          // A file gone since: no longer among the recent ones.
          if (error.status === 404) this.recent = this.recent.filter((p) => p !== path);
          if (!coarse()) this.focusTarget().focus();
        }
      }

      // openAny opens path by its kind: media and images by the name, else
      // text, and an image when the server says it is not text.
      async openAny(path) {
        if (mediaKind(path)) return this.openMedia(path);
        if (imageName(path)) return this.openImage(path);
        try {
          return await this.openText(path);
        } catch (error) {
          if (error.status !== 415) throw error;
          return this.openImage(path);
        }
      }

      async openText(path) {
        const ready = this.text.ready();
        const data = await this.readFile(path);
        const split = lines(String(data.content ?? ''));
        if (!split) throw Object.assign(new Error(mixedEnding()), { blocked: true });
        await ready;
        return { path: typeof data.path === 'string' ? data.path : path, eol: split.eol, content: split.text, version: String(data.version || ''), value: split.text, start: 0, end: 0, scroll: 0, readOnly: data.writable === false };
      }

      readFile(path) {
        return api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/file?path=' + encodeURIComponent(path), { timeoutMs: 70000 });
      }

      rawURL(path) {
        this.rawSeq = (this.rawSeq || 0) + 1;
        return '/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/raw?path=' + encodeURIComponent(path) + '&n=' + this.rawSeq;
      }

      // loadImage shows the raw route in an img (never a blob: URL of this
      // origin, so that the image opened by itself keeps the route's
      // sandboxing CSP). When it does not load, the route says why.
      // stamp is a file's size and modification time, read before an
      // image's bytes so a change made meanwhile is caught by watch.
      async stamp(path) {
        const st = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/stat?path=' + encodeURIComponent(path), { timeoutMs: 15000 });
        return st.size + ':' + st.mtime;
      }

      // watch follows changes made elsewhere (an agent) to the file shown,
      // while the tab and the page are shown, as VS Code does: an image is
      // reloaded, a text without unsaved changes is updated in place, and
      // one with changes is left for the save to refuse. Other tabs are
      // checked when they show.
      async watch() {
        const doc = this.current;
        if (!doc || doc.media || doc.blocked || this.root.hidden || this.disposed || (typeof document !== 'undefined' && document.hidden) || this.watching) return;
        this.watching = true;
        try {
          const stamp = await this.stamp(doc.path);
          if (doc !== this.current) return;
          if (!doc.image) {
            if (stamp === doc.stamp) doc.pending = null;
            else if (stamp !== doc.pending) doc.pending = stamp;
            else await this.follow(doc, stamp);
          } else if (doc.stamp == null) doc.stamp = stamp;
          else if (doc.stamp !== stamp) await this.reload();
        } catch (_) {
          // gone or unreadable for now: the next round tries again
        } finally {
          this.watching = false;
        }
      }

      // follow reads the text again once its stamp has stayed the same for
      // a round (doc.pending): not halfway through a write, and after the
      // stamp's second (SFTP's modification time has whole seconds). The
      // difference goes in outside the undo history, keeping the cursor and
      // the scroll. doc.stamp is the stamp of the text last read (null:
      // not known yet, so the first stable round reads and compares).
      async follow(doc, stamp) {
        if (this.dirty(doc) || this.saving) return;
        const base = doc.version;
        const saves = this.saves;
        let data;
        try {
          data = await this.readFile(doc.path);
        } catch (error) {
          // Not text any more, or too large: said once for this stamp.
          if (doc !== this.current || (error.status !== 413 && error.status !== 415)) throw error;
          doc.stamp = stamp;
          doc.pending = null;
          this.status.textContent = t('editor.cannotFollow', { path: tilde(doc.path), message: error.message });
          return;
        }
        // A save or a reload meanwhile has the newer text.
        if (doc !== this.current || this.text.hidden || this.dirty(doc) || this.saving || this.saves !== saves || doc.version !== base) return;
        doc.stamp = stamp;
        doc.pending = null;
        const version = String(data.version || '');
        if (version === doc.version) return;
        const split = lines(String(data.content ?? ''));
        if (!split) { this.status.textContent = t('editor.cannotFollow', { path: tilde(doc.path), message: mixedEnding() }); return; }
        doc.eol = split.eol;
        doc.version = version;
        doc.content = split.text;
        this.conflict.hidden = true;
        this.text.replace(split.text);
        this.edited();
        this.status.textContent = t('editor.followed', { path: tilde(doc.path), time: clock() });
      }

      async loadImage(path) {
        const img = element('img', 'editor-image-img');
        img.alt = baseName(path);
        const stamp = await this.stamp(path).catch(() => null);
        const url = this.rawURL(path);
        const loaded = await new Promise((resolve) => {
          img.addEventListener('load', () => resolve(true));
          img.addEventListener('error', () => resolve(false));
          img.src = url;
        });
        if (!loaded) {
          await api(url, { timeoutMs: 70000 });
          throw new Error(t('editor.image.failed'));
        }
        img.addEventListener('click', () => this.toggleFit());
        let size = 0;
        try {
          const entry = typeof performance !== 'undefined' ? performance.getEntriesByName?.(img.src)?.pop() : null;
          if (entry?.decodedBodySize > 0) size = entry.decodedBodySize;
        } catch (_) { /* no resource timing */ }
        if (!size) size = this.dirs[dirOf(path)]?.entries?.find((e) => e.name === baseName(path))?.size || 0;
        return { img, width: img.naturalWidth || 0, height: img.naturalHeight || 0, size, stamp };
      }

      async openImage(path) {
        return { path, image: true, fit: true, ...await this.loadImage(path), content: '', value: '', version: '', eol: '\n', start: 0, end: 0, scroll: 0 };
      }

      // loadMedia plays the media route in an audio or video element, which
      // fetches it in ranges. When it cannot play, the route says why, or
      // (it served the file) the browser cannot: the view says so.
      async loadMedia(path) {
        const kind = mediaKind(path);
        const el = element(kind, 'editor-media editor-media-' + kind);
        el.controls = true;
        el.preload = 'metadata';
        el.setAttribute('aria-label', baseName(path));
        const url = '/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/media?path=' + encodeURIComponent(path);
        const loaded = await new Promise((resolve) => {
          const timer = setTimeout(() => resolve(true), 15000);
          el.addEventListener('loadedmetadata', () => { clearTimeout(timer); resolve(true); }, { once: true });
          el.addEventListener('error', () => { clearTimeout(timer); resolve(false); }, { once: true });
          el.src = url;
        });
        if (!loaded) await api(url, { timeoutMs: 70000, headers: { Range: 'bytes=0-0' } });
        el.addEventListener('error', () => {
          const doc = this.docs.find((d) => d.img === el);
          if (!doc) return;
          doc.unplayable = true;
          if (doc === this.current) this.mediaNote.hidden = false;
        });
        const size = this.dirs[dirOf(path)]?.entries?.find((e) => e.name === baseName(path))?.size || 0;
        return { img: el, media: kind, unplayable: !loaded, url, width: el.videoWidth || 0, height: el.videoHeight || 0, duration: el.duration, size };
      }

      async openMedia(path) {
        return { path, image: true, ...await this.loadMedia(path), content: '', value: '', version: '', eol: '\n', start: 0, end: 0, scroll: 0 };
      }

      showImage(doc) {
        this.imageBox.replaceChildren(doc.img);
        this.image.dataset.fit = doc.media ? 'media' : doc.fit ? 'fit' : 'actual';
        this.imageName.textContent = baseName(doc.path);
        this.imageName.title = tilde(doc.path);
        const length = Number.isFinite(doc.duration) && doc.duration > 0 ? duration(doc.duration) : '';
        this.imageMeta.textContent = [doc.width && doc.height ? doc.width + ' × ' + doc.height + ' px' : '', length, doc.size ? sizeText(doc.size) : ''].filter(Boolean).join(' · ');
        this.imageFit.hidden = !!doc.media;
        this.imageFit.textContent = doc.fit ? '100 %' : t('editor.image.fit');
        this.imageFit.title = doc.fit ? t('editor.image.actual.title') : t('editor.image.fit.title');
        this.imageText.hidden = !/\.svg$/i.test(doc.path);
        this.mediaDownload.href = this.downloadURL(doc.path);
        this.mediaDownload.download = baseName(doc.path);
        this.mediaNote.hidden = !doc.unplayable;
        this.image.hidden = false;
      }

      toggleFit() {
        const doc = this.current;
        if (!doc?.image) return;
        doc.fit = !doc.fit;
        this.showImage(doc);
      }

      // openAsText opens an SVG shown as an image as text instead.
      async openAsText() {
        const doc = this.current;
        if (!doc?.image) return;
        try {
          const text = await this.openText(doc.path);
          const i = this.docs.indexOf(doc);
          if (i < 0) return;
          this.docs[i] = text;
          if (this.current === doc) { this.current = null; this.switchTo(text); } else this.render();
          this.status.textContent = t('editor.openedAsText', { path: tilde(doc.path) });
        } catch (error) {
          this.status.textContent = tilde(doc.path) + ': ' + error.message;
        }
      }

      switchTo(doc) {
        if (doc !== this.current) this.stash();
        this.current = doc;
        this.conflict.hidden = true;
        this.recent = [doc.path, ...this.recent.filter((p) => p !== doc.path)].slice(0, 30);
        if (narrow()) this.listOpen = false;
        this.blockedView.hidden = !doc.blocked;
        if (doc.blocked) {
          this.text.hidden = true;
          this.image.hidden = true;
          this.imageBox.replaceChildren();
          this.blockedName.textContent = baseName(doc.path);
          this.blockedName.title = tilde(doc.path);
          this.blockedText.textContent = doc.blocked + (doc.size ? ' (' + sizeText(doc.size) + ')' : '');
          this.blockedDownload.hidden = !doc.downloadable;
          this.blockedDownload.href = this.downloadURL(doc.path);
          this.blockedDownload.download = baseName(doc.path);
        } else if (doc.image) {
          this.text.hidden = true;
          this.showImage(doc);
        } else {
          this.image.hidden = true;
          this.imageBox.replaceChildren();
          this.text.hidden = false;
          this.text.show(doc);
        }
        this.render();
        this.focusText();
        this.watch();
      }

      async closeDoc(doc) {
        if (this.dirty(doc) && !await askConfirm(t('editor.close.confirm', { name: baseName(doc.path) }), { ok: t('common.close'), danger: true })) return;
        const i = this.docs.indexOf(doc);
        if (i < 0) return;
        this.docs.splice(i, 1);
        dropMedia(doc);
        if (doc === this.current) {
          this.current = null;
          const next = this.docs[Math.min(i, this.docs.length - 1)];
          if (next) { this.switchTo(next); return; }
          this.text.hidden = true;
          this.text.clear();
          this.blockedView.hidden = true;
          this.image.hidden = true;
          this.imageBox.replaceChildren();
          this.conflict.hidden = true;
        }
        this.render();
      }

      edited() {
        if (!this.current) return;
        if (!this.preview.hidden) this.schedulePreview();
        const was = this.current.dirtyShown;
        if (this.dirty(this.current) !== was) this.renderTabs();
      }

      async save(force = false) {
        const doc = this.current;
        if (!doc || this.saving) return;
        if (doc.blocked) { this.status.textContent = tilde(doc.path) + ': ' + doc.blocked; return; }
        if (doc.image) { this.status.textContent = t(doc.media ? 'editor.media.noSave' : 'editor.image.noSave'); return; }
        if (doc.readOnly) { this.status.textContent = t('error.editor_read_only'); return; }
        if (this.sandbox.status && this.sandbox.status !== 'running') { this.status.textContent = t('editor.save.stopped'); return; }
        const value = this.text.value;
        this.saving = true;
        this.saves = (this.saves || 0) + 1;
        this.saveButton.disabled = true;
        this.status.textContent = t('editor.saving');
        try {
          const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/file', {
            method: 'POST', timeoutMs: 70000, body: JSON.stringify({ path: doc.path, content: doc.eol === '\r\n' ? value.replace(/\n/g, '\r\n') : value, base: doc.version, force })
          });
          doc.content = value;
          doc.version = String(data.version || '');
          this.conflict.hidden = true;
          this.status.textContent = t('editor.saved', { path: tilde(doc.path), time: clock() });
          if (doc === this.current) this.focusText();
        } catch (error) {
          if (error.status === 409 && error.changed) {
            this.conflictText.textContent = t('editor.conflict', { name: baseName(doc.path) });
            this.conflict.hidden = false;
            this.status.textContent = t('editor.notSaved');
          } else {
            this.status.textContent = t('editor.saveFailed', { message: error.message });
          }
        } finally {
          this.saving = false;
          this.saveButton.disabled = !!this.current?.image || !!this.current?.blocked || !!this.current?.readOnly;
          this.renderTabs();
        }
      }

      // reload takes the file as it is now, dropping this page's changes.
      async reload() {
        const doc = this.current;
        if (!doc) return;
        if (doc.blocked) {
          try {
            const fresh = await this.openAny(doc.path);
            const i = this.docs.indexOf(doc);
            if (i < 0) return;
            this.docs[i] = fresh;
            if (this.current === doc) { this.current = null; this.switchTo(fresh); } else this.render();
            this.status.textContent = t('editor.reloaded', { path: tilde(doc.path) });
          } catch (error) {
            doc.blocked = error.message;
            if (this.current === doc) { this.current = null; this.switchTo(doc); }
            this.status.textContent = tilde(doc.path) + ': ' + error.message;
          }
          return;
        }
        if (doc.image) {
          this.status.textContent = t('editor.loading', { path: tilde(doc.path) });
          try {
            const old = { ...doc };
            Object.assign(doc, await (doc.media ? this.loadMedia(doc.path) : this.loadImage(doc.path)));
            dropMedia(old);
            if (doc === this.current) this.showImage(doc);
            this.status.textContent = t('editor.reloaded', { path: tilde(doc.path) });
          } catch (error) {
            this.status.textContent = t('editor.reloadFailed', { message: error.message });
          }
          return;
        }
        try {
          const data = await this.readFile(doc.path);
          const split = lines(String(data.content ?? ''));
          if (!split) throw new Error(mixedEnding());
          doc.stamp = null;
          doc.eol = split.eol;
          doc.content = doc.value = split.text;
          doc.version = String(data.version || '');
          doc.readOnly = data.writable === false;
          doc.start = doc.end = doc.scroll = 0;
          doc.state = doc.snapshot = null;
          this.conflict.hidden = true;
          this.previewImages = new Map();
          this.previewShown = null;
          if (doc === this.current) { this.current = null; this.switchTo(doc); }
          this.status.textContent = t('editor.reloaded', { path: tilde(doc.path) });
        } catch (error) {
          this.status.textContent = t('editor.reloadFailed', { message: error.message });
        }
      }

      render() {
        this.empty.hidden = !!this.current;
        this.layoutView();
        this.saveButton.disabled = !this.current || !!this.current.image || !!this.current.blocked || !!this.current.readOnly || !!this.saving;
        this.renderTabs();
        // Started again: read the folders that failed (stopped) again.
        if (this.sandbox.status === 'running' && this.dirsStatus && this.dirsStatus !== 'running') {
          for (const [dir, d] of Object.entries(this.dirs)) if (d.error) delete this.dirs[dir];
        }
        this.dirsStatus = this.sandbox.status;
        if (this.sandbox.status === 'running' && !this.rootAsked && !this.root.hidden) this.loadRoot();
        else if (this.sandbox.status !== 'running') this.rootAsked = false;
        this.renderList();
        const stopped = t('editor.stopped');
        if (this.sandbox.status && this.sandbox.status !== 'running') this.status.textContent = stopped;
        else if (this.status.textContent === stopped) this.status.textContent = '';
      }

      // loadRoot asks where the files are (once per run of the sandbox):
      // ~/work becomes the folder when none is saved, and a root other than
      // / gets a note (recreating the sandbox gives /).
      async loadRoot() {
        this.rootAsked = true;
        try {
          const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/root', { timeoutMs: 70000 });
          if (this.disposed) return;
          if (typeof data.homeDir === 'string' && data.homeDir.startsWith('/')) home = data.homeDir;
          const root = String(data.path || '/').slice(0, 300);
          this.rootPath = root;
          this.rootNote.hidden = root === '/';
          this.rootNote.textContent = root === '/' ? '' : t('editor.homeNote');
          if (root !== '/' && this.dir !== root && !this.dir.startsWith(root + '/')) this.setDir(root); // a folder saved outside an older daemon's home
          if (!this.dirSaved && this.dir === home && data.work === true) {
            this.dir = home + '/work';
            this.dirInput.value = tilde(this.dir);
          }
          this.renderList();
        } catch (error) {
          if (error.code === 'editor_recreate') {
            // OpenShell's SFTP (no daemon): no editor until recreated.
            this.rootNote.hidden = false;
            this.rootNote.textContent = error.message;
            return;
          }
          this.rootAsked = false;
        }
      }

      renderTabs() {
        this.bar.hidden = !this.docs.length;
        this.tabs.replaceChildren(...this.docs.map((doc) => {
          const dirty = this.dirty(doc);
          doc.dirtyShown = dirty;
          const tab = element('span', 'editor-tab');
          tab.setAttribute('aria-selected', String(doc === this.current));
          tab.dataset.dirty = String(dirty);
          // Its tab shows it and its folder in the list.
          const select = button('editor-tab-select', baseName(doc.path), () => this.open(doc.path));
          select.setAttribute('role', 'tab');
          select.setAttribute('aria-selected', String(doc === this.current));
          select.title = tilde(doc.path) + (dirty ? t('editor.unsaved.title') : '');
          if (dirty) {
            const mark = element('span', 'editor-dirty', '●');
            mark.setAttribute('aria-label', t('editor.unsaved'));
            select.append(mark);
          }
          const close = button('editor-tab-close', '×', () => this.closeDoc(doc));
          close.title = t('editor.closeTab', { path: tilde(doc.path) });
          close.setAttribute('aria-label', close.title);
          tab.append(select, close);
          // A middle click closes it (without the browser's autoscroll, or
          // Linux's paste into the text).
          for (const n of ['mousedown', 'mouseup']) tab.addEventListener(n, (event) => { if (event.button === 1) event.preventDefault(); });
          tab.addEventListener('auxclick', (event) => {
            if (event.button !== 1) return;
            event.preventDefault();
            this.closeDoc(doc);
          });
          return tab;
        }));
        // The current tab in view (the row scrolls sideways).
        const shown = this.tabs.querySelector?.('.editor-tab[aria-selected="true"]');
        if (shown?.getBoundingClientRect && this.tabs.getBoundingClientRect) {
          const tab = shown.getBoundingClientRect(), row = this.tabs.getBoundingClientRect();
          if (tab.left < row.left) this.tabs.scrollLeft += tab.left - row.left;
          else if (tab.right > row.right) this.tabs.scrollLeft += tab.right - row.right;
        }
      }

      dispose() {
        this.disposed = true;
        clearInterval(this.watchTimer);
        this.stopPreview();
        this.narrowQuery?.removeEventListener?.('change', this.onNarrow);
        if (typeof document !== 'undefined') document.removeEventListener?.('keydown', this.onKey, true);
        this.root.remove();
      }
    };
  }

  window.IwatoEditor = { marks, folderOf, lines, dirEntries, imageName, languageOf, relativeTo, dropped, panel };
  window.IwatoCode = { mount };
})();
