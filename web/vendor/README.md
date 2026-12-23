# Vendored web assets

## Terminal font

- **Iwato Mono**, derived from Moralerspace **2.0.0** (`MoralerspaceNeonHW-Regular.ttf` and `-Bold.ttf` from `MoralerspaceHW_v2.0.0.zip`, renamed per SIL OFL-1.1 Condition 3 and subsetted into WOFF2 as `fonts/iwato-mono-2.0.0-{regular,bold}-{base,kana,jis1,cjk2,extra}.woff2`) — https://github.com/yuru7/moralerspace/releases/tag/v2.0.0

A pinned stable release. The font is the terminal's (`Iwato Term` in `web/styles.css`, `web/term.js`) and editor's (`Iwato Mono`): half-width 1 : full-width 2 Japanese with Nerd Font icons (eza, starship). Because subsetting and WOFF2 conversion produce a Modified Version under SIL OFL-1.1, `scripts/fonts/subset.mjs` rewrites the OpenType `name` table naming records to `Iwato Mono` / `IwatoMono` (removing the Reserved Font Name `"Moralerspace"` per Condition 3) while preserving the copyright and OFL-1.1 license records (`nameID` 0, 13, 14). Each weight is split into 5 `unicode-range` WOFF2 subsets (`base`, `kana`, `jis1`, `cjk2`, `extra`) covering 100% of the source TTF's cmap so browsers download only the ranges rendered on screen. The production page makes no CDN, font service, analytics, or other third-party resource requests. The font and its original license notice are served from the same embedded filesystem as the application.

`manifest.json` records the font archive SHA-256, source TTF SHA-256 hashes, and SHA-256 hashes of the vendored WOFF2 files. `LICENSE-moralerspace.txt` must stay with redistributions.

To reproduce, run `python3 scripts/fetch-vendor.py`: it downloads the pinned font release zip, verifies the archive and source TTF hashes, runs `scripts/fonts/subset.mjs` with the pinned `scripts/fonts/package-lock.json` (`npm ci --ignore-scripts`), and checks every WOFF2 hash.

## CodeMirror 6 (the editor tab)

`codemirror.js` is CodeMirror 6 with its Lezer grammars and legacy modes, bundled and minified into one script (it sets `window.IwatoCodeMirror`) for `web/editor.js`, which loads it the first time an editor panel shows. Unlike the font, the built file is committed. All packages are MIT licensed (Marijn Haverbeke and others); their notices are in `LICENSE-codemirror.txt`, which must stay with redistributions. The exact versions are in `manifest.json` (`scripts`) and in the first line of the file.

`markdown.js` is marked (MIT), bundled the same way from `scripts/codemirror/markdown.mjs` (it sets `window.IwatoMarkdown`) for the editor's Markdown preview, loaded the first time a preview shows; its notice is in `LICENSE-codemirror.txt` too.

To reproduce, run `scripts/build-codemirror.sh`: `npm ci` of the pinned `scripts/codemirror/package-lock.json` (no install scripts), then esbuild on `scripts/codemirror/entry.mjs`. The same lock gives the same files (their SHA-256 are in `manifest.json`). To update, change the versions in `scripts/codemirror/` (`npm install --save-exact` there), build, and update the hash. `fetch-vendor.py` does not touch it.
