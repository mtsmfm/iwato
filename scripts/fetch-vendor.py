#!/usr/bin/env python3
"""Downloads web/vendor's terminal fonts from the pinned sources in
web/vendor/manifest.json, splits them into deterministic WOFF2 unicode-range
subsets with scripts/fonts/subset.mjs, and checks every archive, source TTF
and WOFF2 file against the recorded hashes. The repository keeps the manifest,
the licenses and the built codemirror.js, not the fonts."""
import hashlib
import http.client
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
import zipfile

scripts_dir = os.path.dirname(os.path.abspath(__file__))
fonts_tool_dir = os.path.join(scripts_dir, "fonts")
root = os.path.join(scripts_dir, "..", "web", "vendor")
fonts_dir = os.path.join(root, "fonts")

with open(os.path.join(root, "manifest.json"), encoding="utf-8") as f:
    manifest = json.load(f)

assets = manifest["assets"]
font_assets = {name: digest for name, digest in assets.items() if name.startswith("fonts/")}


def sha256_bytes(data):
    return hashlib.sha256(data).hexdigest()


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def clean_stale_fonts():
    if not os.path.isdir(fonts_dir):
        return
    expected = {os.path.basename(name) for name in font_assets}
    for entry in os.listdir(fonts_dir):
        if entry not in expected:
            full = os.path.join(fonts_dir, entry)
            if os.path.isfile(full):
                os.remove(full)


def fonts_up_to_date():
    for name, want in font_assets.items():
        path = os.path.join(root, name)
        if not os.path.isfile(path) or sha256_file(path) != want:
            return False
    return True


def fetch(url):
    for attempt in range(5):
        try:
            with urllib.request.urlopen(url, timeout=120) as r:
                return r.read()
        except urllib.error.HTTPError as exc:
            if (400 <= exc.code < 500 and exc.code not in (408, 429)) or attempt == 4:
                raise
            print(f"fetch {url} failed ({exc}); retrying...", file=sys.stderr)
            time.sleep(2 ** attempt)
        except (urllib.error.URLError, http.client.HTTPException, TimeoutError, OSError) as exc:
            if attempt == 4:
                raise
            print(f"fetch {url} failed ({exc}); retrying...", file=sys.stderr)
            time.sleep(2 ** attempt)


if fonts_up_to_date():
    clean_stale_fonts()
    print("web/vendor fonts already up to date")
    sys.exit(0)

npm = shutil.which("npm")
node = shutil.which("node")
if not npm or not node:
    sys.exit("node and npm (mise.toml) are required to build WOFF2 font subsets")

for record in manifest["fonts"]:
    data = fetch(record["archive"])
    if sha256_bytes(data) != record["sha256"]:
        sys.exit("font archive SHA-256 mismatch: " + record["name"])
    source_fonts = record["source_fonts"]
    with tempfile.TemporaryDirectory(prefix="iwato-fonts-") as work:
        extracted = {}
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            for member, want in source_fonts.items():
                ttf_data = z.read(member)
                if sha256_bytes(ttf_data) != want:
                    sys.exit("source font SHA-256 mismatch: " + member)
                dest = os.path.join(work, os.path.basename(member))
                with open(dest, "wb") as f:
                    f.write(ttf_data)
                extracted[member] = dest

        regular_ttf = next(p for m, p in extracted.items() if "Regular" in m)
        bold_ttf = next(p for m, p in extracted.items() if "Bold" in m)

        for fname in ("package.json", "package-lock.json", "subset.mjs"):
            shutil.copy2(os.path.join(fonts_tool_dir, fname), os.path.join(work, fname))

        subprocess.run(
            [npm, "ci", "--no-audit", "--no-fund", "--ignore-scripts"],
            cwd=work,
            check=True,
        )
        out_dir = os.path.join(work, "out")
        styles_css = os.path.join(scripts_dir, "..", "web", "styles.css")
        subprocess.run(
            [node, os.path.join(work, "subset.mjs"), regular_ttf, bold_ttf, out_dir, "--check-css", styles_css],
            cwd=work,
            check=True,
        )

        verified = {}
        for name, want in font_assets.items():
            built = os.path.join(out_dir, os.path.basename(name))
            if not os.path.isfile(built):
                sys.exit("missing generated font subset: " + name)
            with open(built, "rb") as f:
                buf = f.read()
            if sha256_bytes(buf) != want:
                sys.exit("SHA-256 mismatch: " + name)
            verified[name] = buf

        os.makedirs(fonts_dir, exist_ok=True)
        for name, buf in verified.items():
            with open(os.path.join(root, name), "wb") as f:
                f.write(buf)
        clean_stale_fonts()

print("restored web/vendor")
