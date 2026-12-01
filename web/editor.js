// The editor tab (エディタ): open a text file of the sandbox (the SFTP root:
// / with the standard image; paths are absolute), edit it, save it
// (editor.go). Files open as tabs; Ctrl+P (⌘P) finds one (or a folder) in
// the home, /tmp and the workspace by words in its path, searched by the
// server (file_index.go), Ctrl+S (⌘S) saves; phones get the same as
// buttons. A tree of the chosen folder (remembered per sandbox; on the
// left on a PC, a drawer on a phone) reads one directory at a time as it
// is expanded, and shows the open file. A save names the version it was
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
  const treeKey = (name) => 'iwato-editor-tree:' + name;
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
  const sizeText = (n) => n < 1024 ? n + ' B' : n < 1048576 ? (n / 1024).toFixed(1) + ' KB' : (n / 1048576).toFixed(1) + ' MB';
  // The tree's expanded folders per sandbox: in the page, and in the
  // browser's storage when it has one.
  const expandedMemory = new Map();
  const maxExpanded = 300;

  // treeEntries checks a directory listing from the server (editor.go):
  // names without a slash, the kinds it knows, at most 2000.
  function treeEntries(data) {
    const kinds = new Set(['dir', 'file', 'symlink', 'other']);
    const entries = (Array.isArray(data?.entries) ? data.entries : [])
      .filter((e) => e && typeof e.name === 'string' && e.name && e.name !== '.' && e.name !== '..' && !e.name.includes('/') && kinds.has(e.kind))
      .slice(0, 2000)
      .map((e) => ({ name: e.name, kind: e.kind, to: e.to === 'dir' || e.to === 'file' ? e.to : '', size: Number.isFinite(e.size) ? e.size : 0, heavy: e.heavy === true }));
    const total = Number.isFinite(data?.total) ? Math.max(data.total, entries.length) : entries.length;
    return { entries, total, truncated: data?.truncated === true };
  }

  // ancestors are the folders between dir (the tree's root) and the file
  // path, outermost first; null when path is not under dir.
  function ancestors(dir, path) {
    const prefix = dir === '/' ? '/' : dir + '/';
    if (!path.startsWith(prefix)) return null;
    const parts = path.slice(prefix.length).split('/');
    parts.pop();
    const out = [];
    let cur = dir;
    for (const part of parts) out.push(cur = join(cur, part));
    return out;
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
        // The tree: folder (absolute) ->
        // {entries, total, truncated, error, loading, stale}.
        this.treeDirs = {};
        this.expanded = new Set(expandedMemory.get(sandbox.name) || []);
        if (!expandedMemory.has(sandbox.name)) {
          try {
            const saved = JSON.parse(localStorage.getItem(treeKey(sandbox.name)) || '[]');
            if (Array.isArray(saved)) for (const p of saved.slice(0, maxExpanded)) if (typeof p === 'string' && p.startsWith('/')) this.expanded.add(p);
          } catch (_) { /* storage unavailable */ }
        }
        this.treeOpen = !narrow();
        const key = mac() ? '⌘' : 'Ctrl+';
        this.root = element('section', 'side-panel editor-panel');
        this.root.setAttribute('aria-label', t('tab.editor'));
        this.root.hidden = true;
        this.openButton = button('button-subtle', t('editor.open'), () => this.openQuick());
        this.openButton.title = t('editor.open.title', { key });
        this.saveButton = button('button-primary', t('common.save'), () => this.save());
        this.saveButton.title = t('editor.save.title', { key });
        this.closeButton = button('button-subtle', t('common.close'), () => this.onClose?.());

        const folder = element('form', 'editor-folder');
        this.treeButton = button('button-subtle editor-tree-toggle', t('editor.tree'), () => this.toggleTree());
        this.treeButton.title = t('editor.tree.title');
        folder.append(this.treeButton, element('span', 'files-label', t('editor.folder')));
        this.dirInput = element('input', 'text-input editor-dir');
        this.dirInput.type = 'text';
        this.dirInput.placeholder = t('editor.folder.placeholder');
        this.dirInput.setAttribute('aria-label', t('editor.folder.label'));
        this.dirInput.autocomplete = 'off';
        this.dirInput.spellcheck = false;
        this.dirInput.setAttribute('autocapitalize', 'off');
        this.dirInput.value = tilde(this.dir);
        this.reloadList = button('button-subtle', t('editor.reloadList'), () => this.search(2));
        this.reloadList.title = t('editor.reloadList.title');
        folder.append(this.dirInput, this.reloadList);
        folder.addEventListener('submit', (event) => { event.preventDefault(); this.setDir(this.dirInput.value); });
        this.dirInput.addEventListener('change', () => this.setDir(this.dirInput.value));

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
        this.empty = element('div', 'editor-empty');
        this.empty.append(element('strong', '', t('editor.empty')),
          element('p', '', coarse() ? t('editor.empty.touch') : t('editor.empty.keys', { key })));

        this.status = element('p', 'panel-meta editor-status');
        this.status.setAttribute('role', 'status');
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
        quickHead.append(this.quickInput, quickClose);
        this.quick.append(quickHead, this.quickMeta, this.quickList);
        this.quickInput.addEventListener('input', () => { this.active = 0; this.queueSearch(); });
        this.quickInput.addEventListener('keydown', (event) => this.quickKey(event));

        const body = this.body = element('div', 'editor-body');
        body.dataset.mode = 'text';
        body.append(this.text.box, this.preview, this.image, this.empty, this.quick);
        this.tree = element('nav', 'editor-tree');
        this.tree.setAttribute('aria-label', t('editor.tree.label'));
        this.tree.id = 'editor-tree-' + Math.random().toString(36).slice(2);
        this.treeButton.setAttribute('aria-controls', this.tree.id);
        const treeHead = element('div', 'editor-tree-head');
        this.treeTitle = element('span', 'editor-tree-title');
        const treeRefresh = button('button-subtle editor-tree-refresh', t('editor.tree.refresh'), () => this.refreshTree());
        treeRefresh.title = t('editor.tree.refresh.title');
        const treeClose = button('button-subtle editor-tree-close', t('common.close'), () => this.toggleTree(false));
        treeHead.append(this.treeTitle, treeRefresh, treeClose);
        this.treeList = element('ul', 'editor-tree-list');
        this.tree.append(treeHead, this.treeList);
        this.tree.addEventListener('keydown', (event) => {
          if (event.key === 'Escape' && narrow()) { event.preventDefault(); this.toggleTree(false); }
        });
        this.main = element('div', 'editor-main');
        this.main.append(this.tree, body);
        this.root.append(panelHeader({ key: 'tab.editor' }, this.openButton, this.saveButton, this.closeButton), folder, this.rootNote, this.bar, this.conflict, this.main, this.status);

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
        this.text.ready();
        this.text.refresh();
        this.render();
        if (!coarse()) this.focusTarget().focus();
      }

      // focusTarget is what has the keyboard: the text, the image's
      // button, or the open button.
      focusTarget() {
        if (!this.current) return this.openButton;
        if (this.current.image) return this.current.media ? this.current.img : this.imageFit;
        return this.body.dataset.mode === 'preview' ? this.viewButtons[1] : this.text;
      }

      // layoutView shows the current file's text, preview or both.
      layoutView() {
        const doc = this.current;
        const md = !!doc && !doc.image && languageOf(doc.path) === 'markdown';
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
        this.stash();
        this.closeQuick(false);
        this.root.hidden = true;
      }

      // unsaved tells whether a file has changes not saved (the page asks
      // before it is left).
      unsaved() { return this.docs.some((d) => this.dirty(d)); }

      dirty(doc) {
        if (doc.image) return false;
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

      setDir(value) {
        const root = this.rootPath;
        let dir = folderOf(value);
        if (root && root !== '/' && dir !== root && !dir.startsWith(root + '/')) dir = root; // outside what an older daemon serves
        this.dirInput.value = tilde(dir);
        if (dir === this.dir) return;
        this.dir = dir;
        try { localStorage.setItem(dirKey(this.sandbox.name), dir); } catch (_) { /* storage unavailable */ }
        this.status.textContent = t('editor.folder.status', { dir: tilde(dir) });
        this.renderTree();
      }

      // toggleTree shows or hides the tree (on a phone, a drawer over the
      // text).
      toggleTree(open = !this.treeOpen) {
        this.treeOpen = open;
        if (open && this.current) this.reveal(this.current.path);
        this.renderTree();
        if (open && narrow()) this.treeList.querySelector?.('.editor-tree-item')?.focus();
        else if (!open && narrow()) this.treeButton.focus();
      }

      saveExpanded() {
        const list = [...this.expanded].slice(-maxExpanded);
        this.expanded = new Set(list);
        expandedMemory.set(this.sandbox.name, list);
        try { localStorage.setItem(treeKey(this.sandbox.name), JSON.stringify(list)); } catch (_) { /* storage unavailable */ }
      }

      // refreshTree reads the folders again (those shown now; the others
      // when they are expanded).
      refreshTree() {
        for (const [dir, d] of Object.entries(this.treeDirs)) {
          if (d.error) delete this.treeDirs[dir];
          else d.stale = true;
        }
        this.status.textContent = t('editor.tree.refreshing');
        this.treeRefreshing = true;
        this.renderTree();
      }

      // loadDir reads one folder of the tree.
      async loadDir(dir) {
        const d = this.treeDirs[dir] || (this.treeDirs[dir] = {});
        if (d.loading) return;
        d.loading = true;
        try {
          const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/dir?path=' + encodeURIComponent(dir), { timeoutMs: 70000 });
          Object.assign(d, treeEntries(data), { error: '', stale: false });
        } catch (error) {
          Object.assign(d, { error: error.message || t('editor.tree.failed'), stale: false });
        } finally {
          d.loading = false;
        }
        if (this.treeDirs[dir] !== d) return;
        if (this.treeRefreshing && !Object.values(this.treeDirs).some((x) => x.loading)) {
          this.treeRefreshing = false;
          if (this.status.textContent === t('editor.tree.refreshing')) this.status.textContent = t('editor.tree.refreshed');
        }
        this.renderTree();
      }

      // reveal expands the folders down to path, unless one is a heavy
      // folder (node_modules and the like), and scrolls to it. It answers
      // whether it did.
      reveal(path) {
        const dirs = ancestors(this.dir, path);
        if (!dirs) return false;
        let changed = false;
        let parent = this.dir;
        for (const p of dirs) {
          const name = p.slice(p.lastIndexOf('/') + 1);
          if (this.treeDirs[parent]?.entries?.find((e) => e.name === name)?.heavy && !this.expanded.has(p)) return false;
          if (!this.expanded.has(p)) { this.expanded.add(p); changed = true; }
          parent = p;
        }
        if (changed) this.saveExpanded();
        this.revealPath = path;
        return true;
      }

      // showDir shows a folder (a path printed in the terminal) in the open
      // tree: inside the chosen folder expanded, scrolled to and marked;
      // outside it or under a heavy folder, as the chosen folder.
      showDir(path) {
        if (path === this.dir || !this.reveal(path)) {
          this.setDir(path);
          this.foundDir = null;
        } else {
          this.expanded.add(path);
          this.saveExpanded();
          this.foundDir = path;
        }
        this.treeOpen = true;
        this.renderTree();
      }

      renderTree() {
        this.main.dataset.tree = this.treeOpen ? 'open' : 'closed';
        this.treeButton.setAttribute('aria-expanded', String(this.treeOpen));
        this.tree.hidden = !this.treeOpen;
        if (!this.treeOpen || this.root.hidden) return;
        this.treeTitle.textContent = tilde(this.dir);
        this.treeTitle.title = this.dir;
        const at = typeof document !== 'undefined' ? document.activeElement : null;
        const focused = at && this.treeList.contains(at) ? at.dataset?.path : undefined;
        const rows = [];
        this.treeRows(this.dir, 0, rows);
        this.treeList.replaceChildren(...rows);
        const find = (p) => rows.map((li) => li.children[0]).find((b) => b && b.dataset.path === p);
        if (focused !== undefined) find(focused)?.focus();
        if (this.revealPath) {
          const row = find(this.revealPath);
          if (row) { row.scrollIntoView?.({ block: 'nearest' }); this.revealPath = null; }
        }
      }

      treeNote(text, depth, retry) {
        const li = element('li', 'editor-tree-note', text);
        li.style.paddingLeft = (8 + depth * 14) + 'px';
        if (retry) li.append(button('button-subtle', t('common.reload'), retry));
        return li;
      }

      treeRows(dir, depth, rows) {
        const d = this.treeDirs[dir];
        if (!d || d.stale) this.loadDir(dir);
        const shown = this.treeDirs[dir];
        if (!shown.entries && !shown.error) { rows.push(this.treeNote(t('common.loading'), depth)); return; }
        if (shown.error) {
          rows.push(this.treeNote(shown.error, depth, () => { delete this.treeDirs[dir]; this.renderTree(); }));
          return;
        }
        if (!shown.entries.length) rows.push(this.treeNote(t('editor.tree.empty'), depth));
        for (const e of shown.entries) {
          const p = join(dir, e.name);
          rows.push(this.treeRow(e, p, depth));
          if (e.kind === 'dir' && this.expanded.has(p)) this.treeRows(p, depth + 1, rows);
        }
        if (shown.truncated) rows.push(this.treeNote(t('editor.tree.truncated', { shown: shown.entries.length, total: shown.total }), depth));
      }

      treeRow(e, p, depth) {
        const li = element('li', 'editor-tree-row');
        const row = element('button', 'editor-tree-item');
        row.type = 'button';
        row.dataset.path = p;
        row.dataset.kind = e.kind === 'symlink' ? 'link-' + (e.to || 'none') : e.kind;
        if (e.heavy) row.dataset.heavy = 'true';
        row.style.paddingLeft = (8 + depth * 14) + 'px';
        const open = this.expanded.has(p);
        const icon = e.kind === 'dir' ? (open ? '▾' : '▸') : e.kind === 'symlink' ? '↪' : '';
        row.append(element('span', 'editor-tree-icon', icon), element('span', 'editor-tree-name', e.name));
        let title = p;
        if (e.kind === 'dir') {
          row.setAttribute('aria-expanded', String(open));
          if (this.foundDir === p) row.setAttribute('aria-current', 'true');
          if (e.heavy) title += t('editor.tree.heavy');
          row.addEventListener('click', () => {
            if (this.expanded.has(p)) this.expanded.delete(p);
            else this.expanded.add(p);
            this.saveExpanded();
            this.renderTree();
          });
        } else if (e.kind === 'file' || (e.kind === 'symlink' && e.to === 'file')) {
          if (e.kind === 'symlink') title += t('editor.tree.link');
          if (this.current?.path === p) row.setAttribute('aria-current', 'true');
          row.addEventListener('click', () => {
            if (narrow()) this.toggleTree(false);
            this.open(p);
          });
        } else {
          row.disabled = true;
          title += e.kind === 'symlink' ? (e.to === 'dir' ? t('editor.tree.dirLink') : t('editor.tree.brokenLink')) : t('editor.tree.notFile');
        }
        row.title = title;
        li.append(row);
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
        // A folder becomes the tree's, shown, the keyboard on the folder box.
        this.setDir(m.path);
        this.toggleTree(true);
        if (!narrow() && !coarse()) this.dirInput.focus();
      }

      // open opens path as a tab: an image by its name, else as text, and
      // as an image when the server says it is not text. at ({line, col},
      // 1-based) puts the cursor there in a text.
      async open(path, at) {
        this.foundDir = null;
        const go = (doc) => { if (at && !doc.image) this.text.goto(at.line, at.col || 1); };
        const known = this.docs.find((d) => d.path === path);
        if (known) { this.switchTo(known); go(known); return; }
        this.status.textContent = t('editor.opening', { path: tilde(path) });
        try {
          let doc;
          if (mediaKind(path)) doc = await this.openMedia(path);
          else if (imageName(path)) doc = await this.openImage(path);
          else {
            try {
              doc = await this.openText(path);
            } catch (error) {
              if (error.status !== 415) throw error;
              doc = await this.openImage(path);
            }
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
          this.status.textContent = tilde(doc.path) + (doc.media ? t('editor.media.readOnly') : doc.image ? t('editor.image.readOnly') : doc.readOnly ? t('editor.outsideHome') : '');
        } catch (error) {
          this.status.textContent = tilde(path) + ': ' + error.message;
          // A file gone since: no longer among the recent ones.
          if (error.status === 404) this.recent = this.recent.filter((p) => p !== path);
          if (!coarse()) this.focusTarget().focus();
        }
      }

      async openText(path) {
        const ready = this.text.ready();
        const seen = Date.now();
        const [data, stamp] = await Promise.all([this.readFile(path), this.stamp(path).catch(() => null)]);
        const split = lines(String(data.content ?? ''));
        if (!split) throw new Error(mixedEnding());
        await ready;
        return { path: typeof data.path === 'string' ? data.path : path, eol: split.eol, content: split.text, version: String(data.version || ''), value: split.text, start: 0, end: 0, scroll: 0, readOnly: data.writable === false, stamp, seen, unsettled: true };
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
        if (!doc || doc.media || this.root.hidden || this.disposed || (typeof document !== 'undefined' && document.hidden) || this.watching) return;
        this.watching = true;
        try {
          const stamp = await this.stamp(doc.path);
          if (doc !== this.current) return;
          if (!doc.image) {
            if (doc.stamp !== stamp || doc.unsettled) await this.follow(doc, stamp);
          } else if (doc.stamp == null) doc.stamp = stamp;
          else if (doc.stamp !== stamp) await this.reload();
        } catch (_) {
          // gone or unreadable for now: the next round tries again
        } finally {
          this.watching = false;
        }
      }

      // follow reads the text again and puts the difference in, keeping the
      // cursor and the scroll. SFTP's modification time has whole seconds,
      // so a write in the second of a stamp seen keeps the stamp: the text
      // stays unsettled until a read starts 2 seconds after the stamp was
      // first seen.
      async follow(doc, stamp) {
        if (this.dirty(doc) || this.saving) return;
        const started = Date.now();
        if (doc.stamp !== stamp) doc.seen = started;
        const base = doc.version;
        const saves = this.saves;
        let data;
        try {
          data = await this.readFile(doc.path);
        } catch (error) {
          // Not text any more, too large, or gone: said once, not read
          // every round. Network failures are tried again.
          if (!error.status || error.status >= 500 || doc !== this.current) throw error;
          if (doc.stamp !== stamp) this.status.textContent = t('editor.cannotFollow', { path: tilde(doc.path), message: error.message });
          doc.stamp = stamp;
          doc.unsettled = false;
          return;
        }
        // A save or a reload meanwhile has the newer text.
        if (doc !== this.current || this.text.hidden || this.dirty(doc) || this.saving || this.saves !== saves || doc.version !== base) return;
        doc.stamp = stamp;
        doc.unsettled = started - doc.seen < 2000;
        const version = String(data.version || '');
        if (version === doc.version) return;
        const split = lines(String(data.content ?? ''));
        if (!split) { this.status.textContent = t('editor.cannotFollow', { path: tilde(doc.path), message: mixedEnding() }); return; }
        doc.eol = split.eol;
        doc.version = version;
        doc.content = split.text;
        this.conflict.hidden = true;
        this.previewImages = new Map();
        this.previewShown = null;
        if ((data.writable === false) !== !!doc.readOnly) {
          this.text.stash(doc);
          if (doc.state) { doc.start = doc.state.selection.main.anchor; doc.end = doc.state.selection.main.head; }
          doc.readOnly = data.writable === false;
          doc.value = split.text;
          doc.state = null;
          this.text.show(doc);
          this.render();
        } else {
          this.text.replace(split.text);
        }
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
        if (!size) size = this.treeDirs[dirOf(path)]?.entries?.find((e) => e.name === baseName(path))?.size || 0;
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
        const size = this.treeDirs[dirOf(path)]?.entries?.find((e) => e.name === baseName(path))?.size || 0;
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
        this.mediaDownload.hidden = !doc.media;
        if (doc.media) {
          this.mediaDownload.href = doc.url;
          this.mediaDownload.download = baseName(doc.path);
        }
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
        this.reveal(doc.path);
        if (doc.image) {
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
          this.saveButton.disabled = !!this.current?.image || !!this.current?.readOnly;
          this.renderTabs();
        }
      }

      // reload takes the file as it is now, dropping this page's changes.
      async reload() {
        const doc = this.current;
        if (!doc) return;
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
        this.saveButton.disabled = !this.current || !!this.current.image || !!this.current.readOnly || !!this.saving;
        this.renderTabs();
        // Started again: read the folders that failed (stopped) again.
        if (this.sandbox.status === 'running' && this.treeStatus && this.treeStatus !== 'running') {
          for (const [dir, d] of Object.entries(this.treeDirs)) if (d.error) delete this.treeDirs[dir];
        }
        this.treeStatus = this.sandbox.status;
        if (this.sandbox.status === 'running' && !this.rootAsked && !this.root.hidden) this.loadRoot();
        else if (this.sandbox.status !== 'running') this.rootAsked = false;
        this.renderTree();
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
            this.renderTree();
          }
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
          const select = button('editor-tab-select', baseName(doc.path), () => this.switchTo(doc));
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

  window.IwatoEditor = { marks, folderOf, lines, treeEntries, ancestors, imageName, languageOf, relativeTo, panel };
  window.IwatoCode = { mount };
})();
