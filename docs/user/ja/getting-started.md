# 使い始める

[English](../getting-started.md)

## 前提

- Windows 11 と WSL 3.0.1 以上 (WSLc の `wslc.exe` が入ります)。`wsl --update` で更新し (安定版が古いときは `wsl --update --pre-release`)、`wslc.exe --version` で確認します
- x64 か Arm64 の PC。ほかには何も要りません (Docker Desktop もアカウントも不要)
- または (試験的) Apple Silicon の Mac か x64・Arm64 の Linux と Docker 互換のエンジン: [macOS と Linux](#macos-と-linux-試験的) を参照

## インストール

[Releases](https://github.com/mtsmfm/iwato/releases) から `iwato-windows-amd64.exe` (または `iwato-windows-arm64.exe`) をダウンロードし (最初のリリースまでは、`main` の変更のたびに作り直されるプレリリース [edge](https://github.com/mtsmfm/iwato/releases/tag/edge) から)、好きな場所に `iwato.exe` として置きます。自分でビルドするときは [開発](../../dev/development.md) (英語) を参照してください。

exe は署名されていないので、ダウンロードしたものを初めて実行するときに Windows の SmartScreen が警告することがあります (「詳細情報」→「実行」)。

Iwato は `iwato.json`、ログ、秘密、自分のプリセットとプロバイダーのプロファイルを **設定フォルダー** に置きます。Windows は `%LOCALAPPDATA%\iwato`、macOS と Linux は `~/.config/iwato` (`$XDG_CONFIG_HOME` があれば `$XDG_CONFIG_HOME/iwato`) です。場所は「設定」の「起動時の確認」に出ます。起動したフォルダーにすでに `iwato.json` があれば、そのフォルダーを設定フォルダーとして使い続けます (以前からの使い方)。`-config PATH\iwato.json` で別の場所を指定できます。

## 最初の起動

```powershell
.\iwato.exe
```

Iwato は次を行います。

1. `iwato.json` がなければ作ります (サンドボックス 0 個)
2. 起動時の確認 (WSLc・設定)。WSLc を使えないときは、画面に理由と直し方を出し、使えるようになると自動で続けます (「再確認」ですぐ確かめます)。確認の一覧は「設定」にあります
3. サンドボックスとゲートウェイのイメージを ghcr.io から取得します (ビルドはしません)。初回は数分かかります。出力は `image-build.log` です。最初のサンドボックスでは OpenShell の実行用のイメージも quay.io から取得します
4. OpenShell のゲートウェイを WSLc で起動します

Windows では Iwato にコンソールの窓はなく、通知領域 (タスクトレイ) にアイコンを出します。クリックで画面を開きます。メニューには「Iwato を開く」「ログを開く」「Windows の起動時に開始」「終了」があります。起動できないときのエラーはダイアログで出します。

Iwato は既定のブラウザで画面を開きます。アプリ (PWA) をインストール済みならアプリで開きます。コンソール (macOS・Linux、または Windows でターミナルから起動したとき) にも `http://127.0.0.1:17600/#token=...` のような URL が出ます。10 分以内・1 回限りです。共有しないでください。ログイン済みのブラウザーはそのログインのまま開きます。`-browser=false` なら URL を出すだけです。

最初の起動で 17600 (使用中なら次の空いているポート、17669 まで) を使い、`iwato.json` (`"port"`) に覚えます。インストールしたアプリとブラウザーのログインはこのポートに結び付いています。次からこのポートが使用中なら、どのプログラムが使っているかを出し、再試行・今回だけ別のポート・終了を尋ねます (Windows はダイアログで。ほかの OS でコンソールがなければ最大 1 分待ちます)。`-listen 127.0.0.1:PORT` は覚えずに別のポートを使います。

Iwato が動いている間にもう一度起動すると (exe のダブルクリック)、動いている Iwato の画面を開きます。

イメージとゲートウェイの準備の間も画面は開けます (進み具合を表示)。準備が終わると (失敗したときは理由を添えて)、コンソールがあればログインの URL をもう一度表示します。まだ使われていなければ同じ URL、期限切れなら新しい URL、もう使われていれば何も出しません。

あとは:

1. 「サンドボックスを作成」で、名前とイメージ (空欄なら標準イメージ) を指定します。[サンドボックス](sandboxes.md)
2. 「起動」して、ターミナルを開きます
3. 中にエージェントを入れます。[エージェント](agents.md)

## ログインとほかの端末

- 一度ログインしたブラウザは、Iwato を再起動してもログインしたままです。7 日使わないか、ログインから 30 日たつと切れます (どちらも「設定」の「ログイン中の端末」で変えられます)
- ほかのブラウザや端末でログインするには、「設定」の「別端末でログイン」を使います。1 回限りのリンクと QR コード (10 分以内) が出るので、その端末でリンクを開くか、「ログイン」に貼り付けます
- スマホから使うには Tailscale が要ります。[スマホから使う](publishing.md)
- プッシュ通知はサイドバーの「通知を有効化」で有効にします。[ターミナル](terminals.md)
- ブラウザのメニューからアプリ (PWA) としてインストールできます

## コンソールとログ

Windows でダブルクリックして起動したときはコンソールがないので、ログを見ます。それ以外では、コンソールに出すのは、起動時の表示、ログインの URL、起動時の確認に問題があるときの 1 行の案内 (詳しくは画面)、対応が要る警告とエラー (準備の失敗、ドライバの停止、ポートの問題など) だけです。そのほか (ゲートウェイやドライバの出力、イメージのビルド、リクエスト) は設定フォルダーの `iwato.log` (10 MB で `iwato.log.1` に移す) と「設定」の「ログを見る」に出します。`.\iwato.exe serve -verbose` でコンソールにもすべて出します。

## Iwato の更新

GitHub Releases の exe とバイナリは、起動時と 6 時間ごとに新しい版を確認します (edge 版は edge プレリリースの新しいコミット、リリース版は新しいリリース)。あればサイドバーと「設定」に「更新」が出ます。押すと、同じリリースから新しいプログラムをダウンロードし、リリースの SHA-256 と照らして入れ替え、同じ URL で再起動します。画面は自動でつなぎ直し、ログインもそのままです。

サンドボックスとターミナルは動き続けます。自分でビルドしたものは確認しません。

マージ前の変更を試すには、edge 版の「設定」の「PR のビルドを試す」から、開いている PR のビルドを (コミットと一緒に) 選んで入れます。入れ方は更新と同じで (同じ確認。確認の画面にコミット全体が出ます)、その版は同じ PR の新しいビルドだけを知らせ、「edge に戻す」で古い版にも戻れます。マージ前のビルドは壊れていることがあります。リモート接続が壊れると、戻すには PC での操作が必要になることがあります。

### OpenShell を使っていた版からの更新

Iwato はサンドボックスを自分で動かすようになりました。OpenShell を使わない版を初めて起動すると、何かを変える前に確認します。「切り替える」を押すまでは、Iwato を終了して前の版を起動すれば元のまま使えます (自動で更新したときは、Iwato のプログラムの隣に `.old` の付いた前の版が残っています。それを元の名前に戻してください)。切り替えると元には戻せません。OpenShell のコンテナを消すので、サンドボックスの中で動いていたものは終了します。そのあとは次のようになります。

- ホーム、設定、ポリシーとその履歴は残ります。サンドボックスを 1 回ずつ起動してください。ホームはそのままで作り直され、ファイルの所有者がサンドボックスの新しいユーザーに変わります (大きいホームでは数分かかることがあります)。ホームの外にあったものは、「作り直す」と同じく消えます
- プロバイダーは一覧にも付け先にも残りますが、値は OpenShell が持っていたので引き継げません。「プロバイダー」で「再接続」を押すか、値を入れ直してください。自分で足したプロファイルのものは、規則がポリシーにないので、サンドボックスを 1 回起動したあとで、外してつなぎ直してください
- 承認待ちと却下した提案は消えます
- 一部のプログラムだけの規則は効きません。ポリシーのタブに一覧が出て、ボタンですべてのプログラムへの許可に変えられます
- 前の版では、もうそのホームを使えません。先に試すには、別のフォルダーに置いた、`namespace` の違う `iwato.json` で新しい版を動かしてください。自分用のサンドボックスを作り、ほかのものには触りません

## コマンド

```
iwato                 iwato.json がなければ作り、起動する
iwato serve [-config iwato.json] [-listen 127.0.0.1:PORT] [-browser=false] [-background] [-public-origin https://HOST.TAILNET.ts.net] [-session-hours N] [-verbose]
iwato version
iwato help
```

Windows ではトレイのメニューの「終了」で、ほかはコンソールで Ctrl+C で終了します。Iwato を終了・更新してもサンドボックスは止まりません。標準イメージならターミナルも動き続け、次に起動したときにつなぎ直します ([ターミナル](terminals.md))。

## macOS と Linux (試験的)

macOS と Linux では、WSLc の代わりに Docker 互換のエンジンでサンドボックスを動かし、コンピュートドライバは OpenShell の Docker ドライバをそのまま使います ([ADR 0002](../../adr/0002-macos-docker-compatible-runtime.md))。Windows は WSLc のままです。

実機の Mac ではまだ試していません (CI の Linux の Docker で `TestDockerE2E` を、Mac のランナーで macOS 版のテストを流しています)。動かないところがあれば知らせてください。

### 前提

- macOS: Apple Silicon の Mac (ビルドは `darwin-arm64`)
- Linux: x64 か Arm64 のマシン (`linux-amd64`、`linux-arm64`)
- Docker Engine 28.0 以上の Docker 互換のエンジン (OpenShell の前提)。macOS のおすすめは Colima (無料、MIT)。Docker Desktop・OrbStack でも動きますが、商用では有料のことがあります。Linux は [Docker Engine](https://docs.docker.com/engine/install/) (rootful でも rootless でも)

Iwato は `docker` コマンドを実行するので、`DOCKER_HOST`・`DOCKER_CONTEXT`・`docker context use` でエンジンを選べます。

### Colima を用意する (macOS)

```sh
brew install colima docker
colima start --cpu 4 --memory 8
```

`colima start` で Docker の context が `colima` になり、Iwato はそれを使います。

サンドボックスは Colima の Linux の VM で動きます。VM に割り当てた CPU とメモリは、サンドボックスを止めても戻りません。変えるときは `colima stop` してから `colima start --cpu N --memory GiB`。

Docker Desktop では、ホストネットワークを有効にし (Settings → Resources → Network → Enable host networking。OpenShell の supervisor が使います)、Enhanced Container Isolation は無効のままにします。

### Docker Engine を用意する (Linux)

入れて起動し (`sudo systemctl enable --now docker`)、sudo なしで `docker` を使えるようにします (`sudo usermod -aG docker $USER` のあとログインし直す)。rootless Docker でもかまいません。

### Iwato を動かす

プレリリース [edge](https://github.com/mtsmfm/iwato/releases/tag/edge) から `iwato-darwin-arm64`・`iwato-linux-amd64`・`iwato-linux-arm64` のどれかをダウンロードし、好きな場所 (`PATH` の通ったフォルダーでもかまいません) に `iwato` として置き、実行します:

```sh
chmod +x iwato
xattr -d com.apple.quarantine iwato   # macOS のみ
./iwato
```

`chmod +x` でダウンロードしたファイルを実行できるようにします。署名していないので、macOS では `xattr` で Gatekeeper が止める印 (quarantine) を外します。

`./iwato` は最初にエンジンを確かめます: `docker` があってエンジンが動いているか、版、エンジンのアーキテクチャ・CPU・メモリ、上の Docker Desktop の設定。結果は「設定」の「起動時の確認」にあります。エンジンが動いていないときは画面に起動のしかたを出し、動き出すと続けます。あとは Windows と同じです (上記): Iwato が既定のブラウザで画面を開き (Linux は `xdg-open`、macOS は `open`。`-browser=false` なら URL を出すだけ)、サンドボックスを作って起動します。

### Windows との違い

- ホームを残せるのは、サンドボックスの決まり ([ADR 0005](../../adr/0005-sandbox-image-convention.md)。標準イメージなど) に沿ったイメージだけです。OpenShell の Docker ドライバは作業ディレクトリやその親にボリュームを置けないので、`WORKDIR` がホームのイメージは起動できません
- macOS では GPU は使えません (Mac の GPU をコンテナに渡す方法がありません)
- 秘密 (公開のシークレット) は、macOS ではログインキーチェーンが持つ鍵 (項目 `iwato` / `secret-file-key`) で暗号化して保存します。Linux では設定フォルダーの暗号化しないファイル (権限 0600) です
- `iwato.json` に `wslc` はありません。`docker` で CLI のパス (既定は `PATH` の `docker`)、`dockerSocket` でエンジンの中の API のソケットの場所 (既定は `/var/run/docker.sock`。rootful の Docker Engine と、Colima・Docker Desktop・OrbStack の VM の中はこれ。Linux の rootless Docker では CLI の `unix://` の接続先) を指定できます

## 次に

- [サンドボックスとイメージ](sandboxes.md)
- [通信のポリシーと承認](network-policy.md)
- [プロバイダー (認証情報)](providers.md)
- [すべての資料](README.md)
