# サンドボックスのコーディングエージェント

[English](../agents.md)

標準イメージにはエージェントの CLI も設定も入っていません。サンドボックスの中で、サンドボックスのユーザーとして、mise で入れます。すべてホームに入るので、サンドボックスを作り直しても残ります ([サンドボックス](sandboxes.md))。

## インストールの通信

プリセット「ツールのインストール」と「エージェントの CLI」(どちらも作成フォームの既定) で、エージェントのインストールと更新の通信が最初から許されます ([プリセット](network-policy.md#プリセット))。あとから「ポリシー」タブで入れることもできます。

エージェントの API の宛先 (`api.anthropic.com`、`api.x.ai`、`chatgpt.com` など) は既定のプリセットに含まず、エージェントのプロバイダーを付けるか、エージェントの提案を承認します ([プロバイダー](providers.md))。プロバイダーを付けておけば、`mise use -g claude` のあとすぐ `claude` が使えます。ほかに要る通信は、エージェントが提案します ([提案](network-policy.md#規則の提案))。

## Claude Code

```sh
mise use -g claude
```

`~/.local/share/mise/installs/claude/<版>` に入ります。Claude Code 自身の更新は `~/.local/share/claude/versions/<版>` に入ります。API (`api.anthropic.com:443`) は「Claude Code」のプロバイダー ([プロバイダー](providers.md)) を付けるか、提案を承認します。

## Grok Build

```sh
mise use -g grok
```

`~/.local/share/mise/installs/grok/<版>` に入ります。grok 自身の更新は `~/.grok/downloads` に入ります。プロバイダーは「Grok Build」(SuperGrok など個人の xAI のアカウントでログイン) を使います ([プロバイダー](providers.md))。

## Codex

```sh
mise use -g codex
```

mise は GitHub の openai/codex のリリースから入れます。codex は新しい版を知らせるだけで、自分では更新しません (`mise use -g codex@latest` で更新します)。プロバイダーは「Codex」(ChatGPT のアカウント) を使います ([プロバイダー](providers.md#codex-の-chatgpt-でのログイン))。

## Antigravity CLI

```sh
mise use -g agy
```

mise は GitHub の google-antigravity/antigravity-cli のリリースから `~/.local/share/mise/installs/agy/<版>` に入れます。ログインは `agy` 自身で行います。Iwato はそのプロバイダーを用意していません ([プロバイダー](providers.md#antigravity-cli))。ログインと API には、プリセット「Antigravity CLI」を入れます (既定では入りません。作成フォームか、「ポリシー」タブの「プリセット」で入れます)。入れると、サンドボックスのどのプログラムもその API を使えます。更新は `mise use -g agy@latest` で行います。agy 自身の更新は実行ファイルをその場で置き換え、OpenShell はサンドボックスを再起動するまでそれを通信させないため、許可していません。

## そのほかのエージェント

提案を承認して使います。

## エージェント向けのサンドボックスの説明 (`/AGENTS.md`)

標準イメージには `/AGENTS.md` があり、エージェントに環境を説明します: 止められた通信の見え方と規則の提案のしかた、残るもの、認証情報が置き換え用の値であること、パッケージマネージャーの既定 ([サンドボックス](sandboxes.md#パッケージマネージャーの既定))、HTTPS の git、デスクトップ。エージェントはセッションの初めに毎回これを読むので、短くしてあります: 細かいこと (規則の書き方、プロバイダー、エージェントの CLI やブラウザーの入れ方、デスクトップ、GPU) はトピックごとのファイルとして `/etc/iwato/agents/` にあり、`/AGENTS.md` がどのときに読むかを添えて名前を挙げます ([ADR 0035](../../adr/0035-short-agents-md-with-topic-files.md))。どのエージェントも `/AGENTS.md` を自分では読まないので、Iwato はサンドボックスを起動するたびに次を **ないときだけ** 置きます:

- Claude Code: `~/.claude/CLAUDE.md` (`@/AGENTS.md` の 1 行で取り込む)
- Codex: `~/.codex/AGENTS.md` (`/AGENTS.md` へのシンボリックリンク)
- Antigravity CLI: `~/.gemini/AGENTS.md` (`/AGENTS.md` へのシンボリックリンク)

あるファイル (中身が何でも、壊れたシンボリックリンクでも) は変えません。ホームがない・サンドボックスのユーザーのものでない・シンボリックリンクのとき、`~/.claude`・`~/.codex`・`~/.gemini` がシンボリックリンクやファイルのとき、イメージに `/AGENTS.md` がないときは何もしません。置いてほしくなければ、自分の `~/.claude/CLAUDE.md`・`~/.codex/AGENTS.md`・`~/.gemini/AGENTS.md` を作ります (空でも構いません。ホームは残ります)。自分のファイルから取り込むには `@/AGENTS.md` の行を足します。その他のエージェントは、そのエージェントの全体の指示ファイルから `/AGENTS.md` を読むように書きます。

## テーマ

`/AGENTS.md` は、取り組んでいる作業の名前を短く知らせることもエージェントに頼みます (`iwato-topic "検索を速くする"` というコマンド)。サイドバーは、エージェントが終わるか別の作業の名前を知らせるまで、それをターミナルの名前として表示します。知らせるかどうか、どんな言葉にするかはエージェント次第で、知らせがなければタイトルを表示します。

- Claude Code は、このコマンドを初めて実行するときに許可を求めます。先に許可しておくには、`~/.claude/settings.json` の `permissions.allow` に `"Bash(iwato-topic:*)"` を足します
- このコマンドの入ったイメージが必要です。古いサンドボックスは作り直してください
- tmux の中では使えません
