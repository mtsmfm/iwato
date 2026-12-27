# プロバイダー (認証情報)

[English](../providers.md)

プロバイダーは、認証情報 (トークン、API キー、OAuth の許可) を OpenShell のゲートウェイに預けるものです。プロバイダーを付けたサンドボックスのプログラムには、環境変数に置き換え用の値 (プレースホルダー) だけが渡り、リクエストが認証情報を付けた宛先に届くときに OpenShell のプロキシが本物の値に置き換えます。Iwato は値を二度と表示しません。

## 追加と付け外し

サイドバーの「プロバイダー」を開き、種類を選んで名前 (あとから変えられません。例: `github-personal`) を付け、値を入れます。種類ごとに、設定される変数と値の送り先が表示されます。

プロバイダーは作成フォームで付けるか、あとからサンドボックスのメニューの「プロバイダー」で付け外しします。動いているサンドボックスでの付け外しは再起動で反映されます。それまでは「再起動待ち」、サンドボックスが変更を取り込むまでは「反映待ち」と表示されます。プロセスが動いている間に付けたプロバイダーは、その後に起動したプロセスにだけ届きます。Iwato の種類のプロバイダーを付けると、その規則がサンドボックスのポリシーに加わります (下記)。すでにある規則と食い違うときは、その規則を示して直し方を選べます。

Iwato のプロバイダーの種類:

| 種類 | 変数 | 説明 |
|---|---|---|
| 「Claude Code」 | `CLAUDE_CODE_OAUTH_TOKEN` | Claude のアカウントでログイン (下記)。api.anthropic.com に送ります |
| 「Grok Build」 | `XAI_OAUTH_TOKEN` | xAI のアカウントでログイン (下記) |
| 「Codex」 | `CODEX_CHATGPT_ACCESS_TOKEN`、`CODEX_CHATGPT_ACCOUNT_ID` | ChatGPT のアカウントでログイン (下記)。chatgpt.com/backend-api/codex と /backend-api/wham に送ります |
| OpenRouter | `OPENROUTER_API_KEY` | openrouter.ai/api |
| 「MCP サーバー (OAuth)」 | `MCP_名前_TOKEN` | URL で指定するリモートの MCP サーバー (Jira と Confluence の Atlassian のもの、Linear など) に OAuth で接続 (下記)。`claude` がその URL に送ります |
| GitHub | `GH_TOKEN`、`GITHUB_TOKEN` | `gh` と HTTPS の git が使います。読み取りと clone・fetch。書き込みと push は提案の承認で |
| Hugging Face | `HF_TOKEN`、`HUGGING_FACE_HUB_TOKEN` | ダウンロードだけ。アップロードはポリシーの提案の承認で。ファイルの CDN (`*.hf.co` など) には値を送らないので、その提案は読み取りで承認します |
| Civitai | `CIVITAI_API_TOKEN`、`CIVITAI_TOKEN` | 読み取りとダウンロードだけ。生成 (Buzz を使う) は提案の承認で。ダウンロードの転送先には値を送らないので、その提案は読み取りで承認します |
| Comfy Cloud | `COMFY_CLOUD_API_KEY`、`COMFY_API_KEY` | ワークフローの実行 (クレジットを使う) もできます |
| fal | `FAL_KEY` | fal.run とキューでのモデルの実行 (クレジットを使う)、アップロードの開始 (rest.fal.ai)、Platform API の読み取り (api.fal.ai)。生成物とアップロード先は fal の CDN (v3.fal.media など) で値を送らないので、その提案は認証情報を付けずに承認し、アップロードをやり直します (fal-client は CDN に届かないと別の保存先に切り替え、その提案にはキーが付いています。認証情報を付けて承認しないでください)。リアルタイム (WebSocket) は提案の承認で。**注意:** これを付けたサンドボックスは、キューの実行の `fal_webhook` で結果を任意の URL に送らせたり、fal 上の他人のアプリに入力を渡したりできるので、データの行き先はサンドボックスのネットワークポリシーで制限できなくなります |
| Vast.ai | `VAST_API_KEY` | 読み取りとオファーの検索だけ。インスタンスの作成は提案の承認で |
| RunPod | `RUNPOD_API_KEY` | 読み取りだけ (api.runpod.io、rest.runpod.io、api.runpod.ai、hapi.runpod.net)。Pod の作成・起動とサーバーレスの実行は提案の承認で |
| Modal | `MODAL_TOKEN_ID`、`MODAL_TOKEN_SECRET` | `modal` CLI と Python クライアント (api.modal.com と api.modal2.com、関数の呼び出し先 input-plane.*.modal.com への HTTP/2 の gRPC)。アプリの実行やデプロイ (費用がかかる) もできます。**注意:** これを付けたサンドボックスは Modal でコードを実行できます。Modal からはインターネットに自由に出られるので、データの行き先はサンドボックスのネットワークポリシーで制限できなくなり、そのコードはワークスペースの Modal Secrets も読めます |
| Cloudflare | `CLOUDFLARE_API_TOKEN` | 読み取りだけ (api.cloudflare.com/client/v4)。デプロイや DNS の変更は提案の承認で。`CLOUDFLARE_ACCOUNT_ID` は秘密ではないので自分で設定 |
| Backblaze B2 | `B2_APPLICATION_KEY_ID`、`B2_APPLICATION_KEY` (と `RCLONE_B2_ACCOUNT`、`RCLONE_B2_KEY`) | B2 のネイティブ API (`b2` CLI、b2sdk、rclone の b2)。キーは api.backblazeb2.com の認証にだけ送ります。読み取りとダウンロードだけで、アップロード・削除・バケットの変更は提案の承認で (アップロード先の `pod-*.backblaze.com` にはキーを送りません)。認証で 24 時間有効なトークンが返り、サンドボックスから見えます。キーは使うバケットと権限に絞って作ってください。S3 互換 API には使えません |

実機で確かめたのは今のところ GitHub と、専用の種類だったころの Atlassian (今は「MCP サーバー」に置き換え) だけです。

種類ごとの OpenShell のプロファイルは「プロファイルを YAML で見る」で見られます。どこから来たものか (Iwato 同梱、カスタム、ゲートウェイから) を印で示します。OpenShell の CLI で取り込んだプロファイルはゲートウェイから読み、OpenShell の形式の YAML に書き出すので、元のファイルのコメントや書式は残りません。

Iwato にないプロファイルのプロバイダー (OpenShell の CLI で作ったものなど) は「その他」にプロファイルの id とともに並びます。ほかと同じく外したり削除したりできますが、値は Iwato では変えられません。

## 認証情報の送り先

認証情報は、ポリシーの宛先のうち認証情報を付けたものにだけ送られます ([ADR 0022](../../adr/0022-iwato-owns-the-sandbox-policy.md))。Iwato の種類は自分の宛先を持たず、プロバイダーを付けるとその規則がサンドボックスのポリシーに加わり (「認証情報: 名前」と表示)、外すとその認証情報を付けた宛先がすべてポリシーから外れます。規則が許すのは種類に要るものです: GitHub は読み取り (API の GET、GraphQL の query) と clone・fetch、Claude Code・Grok Build・OpenRouter はそれぞれの API、MCP サーバーはサーバーが読み取り専用と示すツール、ほかは表のとおりです。規則はほかの規則と同じように直せます。

書き込みは提案から許可します。認証情報を付けた宛先の下への提案を承認すると、最初から認証情報が付きます。認証情報の宛先のホストへの提案では、承認の画面で付けるかを選べます (最初は付けません)。プロバイダーはどのサンドボックスでも共通ですが、規則はサンドボックスごとです。

プロキシで絞れないものは、認証情報自体で絞ってください:

- GitHub: GraphQL の引数と、push で書き込むブランチは見られません。使うリポジトリと権限に絞った [fine-grained token](https://docs.github.com/en/authentication/keeping-your-account-secure/managing-your-personal-access-tokens) を使います。
- MCP サーバー: ツールは名前でしか絞れず、引数 (どのサイト・プロジェクトか) は見られないので、OAuth のスコープで絞ります。最初に許可するのはサーバー自身が読み取り専用 (`readOnlyHint`) と示すツールです。信頼できるサーバーだけをつなぎ、「許可するツールを選ぶ」で確かめてください。Atlassian の URL は最後が `?tools=all` なので、どのツールも自分の名前で呼ばれます。付けないと Atlassian はほとんどのツールを `execute` 系のツール経由で呼び、そのツールは引数でツールの名前を渡すので読み取りのツールになりません。

これより前に作ったプロバイダー (それぞれ自分のプロファイルを持つもの) は、作ったときのまま動き、そう表示されます。規則をポリシーで扱うには追加し直してください。

## カスタムのプロバイダー

「カスタムを YAML で追加」で、OpenShell のプロバイダーのプロファイルとして自分の種類を追加できます。Iwato は保存の前に lint と自分の検査をし、設定フォルダーの `profiles/ID.yaml` に保存します (Iwato の起動時に読むので、ほかのエディタでも直せます)。`iwato-` で始まる ID は Iwato のもののために予約されています。カスタムのプロファイルには `endpoints` が必要です。OpenShell は、宛先に結びついた資格情報しかサンドボックスに渡しません (Iwato 同梱のプロファイルにはありませんが、つなぐと Iwato がそのためのルールを足します)。OpenShell は資格情報を `auth_style` が示す場所にだけ入れます (`bearer` と `basic` は `Authorization` ヘッダー、`header` は `header_name`、`query` は `query_param`、`path` は `path_template`)。指定がなければ `Authorization` だけです。サービスがキーをほかのヘッダー、クエリー、パスで受け取るときは指定してください。ほかの場所に入れたプレースホルダーは 403 (`credential_placement_mismatch`) になります。

## OAuth のプロバイダー

MCP サーバー、Claude のアカウントでのログイン、xAI のサブスクリプションでは、Iwato がログインを行い、refresh token をゲートウェイに渡し (以後はゲートウェイが更新します)、自分では持ちません ([ADR 0009](../../adr/0009-refresh-tokens-stay-in-the-gateway.md))。Iwato の設定フォルダーに refresh token が置かれることはありません。

### URL で指定する MCP サーバー

「MCP サーバー (OAuth)」は、クライアントを自分で登録させる (dynamic client registration) リモートの MCP サーバー (Atlassian の Jira と Confluence: `https://mcp.atlassian.com/v2/mcp?tools=all` (URL の欄の候補にあります)、Linear、Notion、Sentry、Cloudflare、Hugging Face など) につなぎます。URL を入れます。名前を空にするとホスト名から付け (`mcp.linear.app` なら `linear`)、変数は `MCP_名前_TOKEN` (`MCP_LINEAR_TOKEN`) です。Iwato は `Iwato (名前)` として登録するので、サーバーの許可の画面や接続済みアプリの一覧にプロバイダー名が出ます。スコープは最初、サーバーが示すものすべてに印が付いているので、要らないものは外します。サーバーのページで許可します。スマホなど別の端末で許可したときは、許可のあとに開けなかったページのアドレスをコピーして Iwato に貼り付けます。許可すると Iwato はサーバーのツールを一度読み、許可されたスコープ、ツールのうち許可する数 (最初はサーバーが読み取り専用と示すもの)、サンドボックスの `claude` に登録するコマンドを表示します。クライアントにシークレットを発行するサーバーにもつなげます (シークレットは refresh token と一緒にゲートウェイに渡します)。事前にクライアントの登録が要るサーバー (GitHub、Asana のもの) にはこの方法ではつなげません。

「プロバイダー」には更新の状態が出て、「今すぐ更新」ですぐに更新できます。許可を取り直す必要があるときは「再接続」を使います (Claude のログインと xAI のサブスクリプションも同じ)。再接続するとプレースホルダーが変わるので、付けているサンドボックスは再起動が要ります。「再接続」はツールも読み直しますが、付けているサンドボックスの規則は変わらないので、新しい一覧にするにはプロバイダーを外して付け直すか、許可するツールを保存し直します。

ツールは「プロバイダー」の一覧で選びます。プロバイダーの行 (ツールの数を示します) の「許可するツールを選ぶ」を押すと、読み取り専用のツールとそれ以外が、許可しているものに印が付いた状態で並びます。どれでも印を付け外しして「許可を保存」を押すと、そのプロバイダーを付けたサンドボックスから、印を付けたツールを承認なしに呼べるようになります (すぐに反映され、再起動は要りません)。ポリシーの提案では MCP のツールを指定できないので、エージェントからは頼めません。ここで許可してください。サーバーが MCP で決まっているもの以外に受ける method (`events/list` など) はツールではなく、名前を書いたものだけ通ります。同じダイアログに 1 行に 1 つ書いてください ([ADR 0039](../../adr/0039-the-owner-allows-an-mcp-servers-other-methods.md))。サーバーの同じホストにあるほかのパス (ファイルのダウンロードや普通の API) は、ふつうの規則で許可します。エージェントがメソッドとパスを提案するか、ポリシータブで自分で足します。プロバイダーの認証情報は付きません。これができる前からプロバイダーを付けていたサンドボックスでは、許可するツールを一度保存すると提案が届くようになります。規則 `provider_名前_blocked` は何も許可しません。この提案を OpenShell に受け付けさせるためのものです ([ADR 0045](../../adr/0045-an-mcp-servers-other-paths-take-rest-rules.md))。再接続しても、サーバーがまだ示すツールの選択と、method は残ります。プロバイダーを削除すると、その種類も消えます。違うサーバーのプロバイダーは 1 つのサンドボックスにいくつでも付けられますが、同じサーバーのプロバイダーを 2 つは付けられません (OpenShell が 1 つの宛先に 2 つの認証情報を認めないため)。

以前の「Atlassian」の種類のプロバイダーは、Iwato がもう扱わない種類として表示されます。削除して Atlassian を URL でつなぎ直し、サンドボックスでは新しいコマンドで MCP を登録し直してください (変数は `MCP_名前_TOKEN` に変わります)。

### Claude Code の Claude のアカウントでのログイン

Iwato が `claude auth login` と同じく、Claude Code 自身の公開クライアント ID でログインします (Anthropic が Iwato に発行したものではありません)。PC では「Claude でログイン」で許可すると自動で Iwato に戻ります。スマホでは「スマホなどでログイン (コードを貼る)」で許可し、Claude のページに出たコード (`コード#…`) を貼り付けます。サンドボックスの `claude` は `CLAUDE_CODE_OAUTH_TOKEN` を読みます。`/usage` が使えるよう、Iwato がトークンのスコープ (`CLAUDE_CODE_OAUTH_SCOPES`) も設定します (`~/.config/iwato/env`)。動いているサンドボックスに付けたときは、新しいターミナルを開いてください。claude.ai のコネクターはプロバイダーの規則がそのホストを許可していないので使えません。確かめるには `claude -p 'hello'`。

サブスクリプション (Free、Pro、Max) の OAuth トークンの扱いは Anthropic の規約が定めています: [Legal and compliance](https://code.claude.com/docs/en/legal-and-compliance)。トークンを使うのはサンドボックスの Claude Code だけですが、ログインは Iwato が Claude Code のクライアント ID で行います。ゲートウェイの最初の更新が失敗すると Iwato がそう表示します。

「Claude Code (セットアップトークン)」の種類はなくなりました。この種類で作ったプロバイダーはそのまま使え、「その他」に表示されます。外すことも削除することもできます。

### Codex の ChatGPT でのログイン

Iwato が auth.openai.com に Codex のデバイスコードのログインでログインします (PC でもスマホでも同じ手順)。ログインには Codex 自身の公開クライアント ID を使います。先に ChatGPT の設定 (セキュリティ) で Codex のデバイスコードのログインを有効にしてください。サンドボックスでは、ターミナルが `~/.codex/auth.json` を、トークンはプロバイダーのプレースホルダー、ChatGPT のアカウント ID は実際の値で書くので (ないとき、または Iwato が書いたものだけ。アカウント ID は秘密ではなく、Codex が自分のワークスペースと照らし合わせます)、`codex` はログインした状態で起動します。前の版でログインした Codex のプロバイダーは、一度「再接続」してから再起動します (それまでは `codex` が `selected workspace missing from routing discovery` で失敗します)。トークンはゲートウェイが更新します。このファイルの中身は表示しないでください (エージェントの会話にプレースホルダーが入るとその会話は止まります)。前に `codex login` していたら `codex logout` してから新しいターミナルを開きます。確かめるには `codex exec 'hello'`。Codex のアプリ (コネクター)・プラグイン・テレメトリーはプロバイダーの規則に含まないので、その提案は承認するか拒否します。

「OpenAI API」の種類はなくなりました。この種類で作ったプロバイダーは「プロバイダー」で消すまで残ります。外してから消してください。API キーを使うときは [カスタムのプロバイダー](#カスタムのプロバイダー) を作ります。

### Antigravity CLI

Iwato は Antigravity CLI (agy) のログインを用意していません。2026 年 11 月から、Antigravity をサードパーティのソフトウェアで使うと Antigravity の利用や Google アカウントそのものが停止される、という報告があり、Iwato のログイン (agy 自身のクライアントで行い、ゲートウェイが更新する) もそれに当たるとみなされるかもしれないためです。使うときは、サンドボックスにプリセット「Antigravity CLI」(ログインと API の通信) を入れて、その中で `agy` 自身でログインしてください ([エージェント](agents.md#antigravity-cli))。その場合トークンはプレースホルダーではなく本物がサンドボックスの中 (`~/.gemini/antigravity-cli/`) に置かれ、中のプログラムが読めます。前の版で作ったプロバイダーは、「プロバイダー」で消すまで残ります。消してから、Iwato がプレースホルダーで書いた `~/.gemini/antigravity-cli/antigravity-oauth-token` も消してください。

### Grok Build の xAI のサブスクリプション

Iwato が auth.x.ai にデバイスコードでログインします (PC でもスマホでも同じ手順)。ログインには Grok Build 自身の公開クライアント ID を使っており、xAI が Iwato に発行したものではありません。サンドボックスでは、`grok` がこのトークンを使うよう、Iwato がターミナルに `GROK_AUTH_PROVIDER_COMMAND` を設定します (`~/.config/iwato/env` に書き、標準イメージのシェルが読みます)。前に `grok login` していたら `grok logout` してください。確かめるには `grok -p 'hello'`。

## サブスクの使用量

動いているサンドボックスに `claude`、`codex`、`agy` のどれかが入っていて、サブスクのアカウントでログインしていると、サイドバーの合計の下に「サブスクの使用量」が出ます。サービスごとにグループ化し、実際にある枠だけを 1 行ずつ表示します (Claude の Fable の週や、使ったあとの Gemini の Claude and GPT models のような別枠は、その下に字下げして出ます)。各行に枠の種類・使用率 (%)・リセットまでの残り時間・バーを表示し、週の枠には「均等に使ったら今ここ」の目印と見込みペース倍率 (`1.4×` は黄、`2.0×` 以上は赤) も付きます。バーの色は設定の「リソースの表示」のしきい値 (既定 80% と 95%) とペースの厳しさに従い、重ねると詳しい時刻や見込みが出ます。クリック (タップ) すると、その枠のグラフを開きます: 使用率の推移、前の週、均等なペース、リセットまでの見込み。Iwato は設定フォルダ (`usage-history.jsonl`) に 8 週間分の値を残します。古い値は薄く出し、重ねると理由が出ます。スマホでは「≡」のメニューに出ます。Windows ではトレイのアイコンのツールチップにも、サービスごとに 1 行で出ます。

Iwato は、CLI が入っていてログインしている (Iwato のプロバイダーでも、CLI 自身のログインでも) 動いているサンドボックスの中で、各サービスの CLI に使用量を聞きます。ページを開いている間は 5 分ごと、ほかは 30 分ごとです。Iwato 自身は使用量の API を呼びません。モデルにプロンプトは送りません。

- Claude: `claude` の `get_usage` 要求 (`/usage` の元のデータ)。Anthropic が実験的としているので、変わることがあります
- Codex: `codex app-server` の `account/rateLimits/read`
- Gemini (Antigravity): `agy -p /usage --output-format json`。Google はこれを実行してよいと言っています

別のサンドボックスは別のアカウントでログインしていることがあるので、最後に読んだサンドボックスが動いている間はそこで読みます。そのサンドボックスが停止していてほかでも読めない間は、最後に読んだ値を「◯分前の値」として出し、ログアウトや削除をすると行は消えます。読めないときは、そのサンドボックスのターミナルで CLI を起動し、求められたらログインし直し、古ければ更新してください。Grok はまだ出ません。
