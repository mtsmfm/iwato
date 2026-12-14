# デスクトップと GPU

[English](../desktop.md)

標準イメージには、GUI のアプリ用のデスクトップが入っています: Xfce・Firefox・Selkies (ブラウザで見るリモートデスクトップ) と Mesa の d3d12 です。特定のエージェントに依らず、すべてサンドボックスのユーザー `dev` (root なし) で動きます。根拠と未確認の点 (英語): [docs/dev/gpu.md](../../dev/gpu.md)。

## 起動と表示

- 起動: サンドボックスのターミナルで `iwato-desktop` (裏で起動します。ログは `~/.cache/iwato-desktop.log`)。すでに動いていればそう表示します。`iwato-desktop status` で状態、`iwato-desktop stop` で停止、`iwato-desktop run` は前面で動かします
- 表示: 「ポート」タブで **6080** のリンクを開きます ([ポートの公開](publishing.md))。デスクトップ自体にログインはありません: loopback だけで待ち受け、誰が開けるかは公開のしかたで決まります (「この PC だけ」ならこの PC のブラウザー、Tailscale なら「通すログイン名」に入れた人の端末)
- サンドボックスの起動時に自動では起動しません。サンドボックスを停止するとデスクトップは突然終わりますが、残った古いロックやソケットは次の `iwato-desktop` が片付けます
- デスクトップの中では、リンクはそのデスクトップの Firefox で開きます (`BROWSER=firefox`)。`iwato-desktop-doctor` で、リンクをクリックしたときに何が使われるかを表示します
- `IWATO_DESKTOP_PORT` でポートを、`IWATO_DESKTOP_ARGS` で Selkies のオプションを足せます (例: `--encoder=jpeg`)

## GPU

GPU は任意です。サンドボックスの作成時に「GPU を使う」を入れると (あとから「作り直す」でも変えられます)、GPU で描画・エンコードします。入れなくても CPU 描画で動きます。WSLc は GPU をまるごと渡すので (`--gpus all`)、台数や機種は選べません。カードに GPU の印が出ます。

- NVIDIA は WSL と同じく CUDA が使えます。AMD と Intel は D3D12 / DirectML と Mesa の d3d12 です (`/dev/dri` はありません)
- CUDA 以外の描画は Mesa の d3d12 を通ります: GPU の OpenGL ES 3.1 (EGL) です。GPU の Vulkan はありません: WSL の NVIDIA ドライバーには Windows 用の Vulkan ドライバーしかなく、Ubuntu の Mesa には dozen (D3D12 上の Vulkan) がありません。そのため WebGPU は OpenGL ES の互換モードで動きます。dawn.node (npm の `webgpu`) では `create(['backend=opengles'])` と `requestAdapter({ featureLevel: 'compatibility' })` を使い、デスクトップの外では `EGL_PLATFORM=surfaceless` をそのコマンドに付けます (X のディスプレイがないと Mesa の EGL が失敗するため)。イメージはこれをすべてのシェルには設定しません: 設定すると Chromium の WebGL が GPU を使わなくなるためです
- Chromium (Playwright の headless shell も): `--use-angle=gl-egl` で WebGL が GPU で動きます。付けないと headless の Chromium は SwiftShader (CPU) で描きます。WebGPU はさらに `--enable-unsafe-webgpu --use-webgpu-adapter=opengles` を付け、`featureLevel: 'compatibility'` で要求します: headless でもデスクトップでも GPU になります。オプションなしの `requestAdapter()` は SwiftShader か adapter なしです。`--force-webgpu-compat` を付けるとこれも GPU になりますが、デスクトップでは `--use-angle=gl-egl` を付けないときだけです
- どのサンドボックスにも 1 GB の `/dev/shm` を付けます (Firefox は Docker の既定の 64 MB では落ちるため)
- Docker のエンジンでは、Docker が CDI で NVIDIA の GPU を使えるとき (NVIDIA Container Toolkit の CDI の定義) だけ「GPU を使う」が出ます。macOS では出ません ([ADR 0002](../../adr/0002-macos-docker-compatible-runtime.md))
