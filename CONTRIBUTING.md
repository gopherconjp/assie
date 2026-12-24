# 開発に参加する

## 準備

必要なものは [README](README.md#入れ方) と同じです。ツールは `mise install` で揃います。

クローン後に `git config --local core.hooksPath .githooks` を設定する。コミット前は lint、push 前はテストが動く。 PR では CI（`.github/workflows/ci.yml`）でも lint とテストが動き、通らないと main にマージできない。

Go のコードを変えた PR には、mutation testing の結果がコメントで付く。変わった行のうちテストが見逃した書き換えが「直すところ」に並ぶので、必要なものにテストを足す。スコアが低くてもマージは止めない（[ADR 20261223094500](docs/adr/20261223094500-mutation-testing-comment.md)）。

## コマンド

```sh
mise run test   # go test -race ./... と、dashboard の Vitest・ビルド・デプロイの予行（載せない）
mise run lint   # nocomment 入りの golangci-lint・go-arch-lint check・go fix -diff と、dashboard の oxlint・oxfmt・型の検査
mise run fmt    # go fix・golangci-lint fmt と、dashboard の oxlint --fix・oxfmt
mise run mutation  # origin/main から変わったファイルで mutation testing（gomu）を動かし、結果を bin/mutation/comment.md に書く
mise run mutation:package internal/clip  # 1 つのパッケージだけ mutation testing を動かす
mise run e2e    # 本物の claude で、権限の確認・作業中に届いた DM への返事・メンバーの依頼の制限を通す（利用枠を使う）
mise run eval   # tools/eval/cases/*.yaml の場面で読み手・内省役を動かし、LLM が期待どおりか採点する（利用枠を使う）
mise run generate  # mimic でモックを作り直す
mise run //dashboard:dev  # 様子を見る画面を手元で動かす（Access のログインは済んだことにする）
```

`dashboard` のタスクと道具は `dashboard/mise.toml` に書く。リポジトリのルートからは、mise のモノレポの書き方（`//dashboard:<タスク>`）で呼ぶ。依存は、タスクが `package-lock.json` のとおりに入れる。

`dashboard` は、main にマージすると Workers Builds が Cloudflare に載せる（設定は [README](README.md#様子を画面で見る)）。Workers Builds が使う Node.js は `dashboard/.node-version` で決まるので、`dashboard/mise.toml` と揃える。

## リリース

main にマージすると、tagpr が次のバージョンのリリース PR を作るか更新する。リリース PR をマージするとタグが付き、同じ workflow で GoReleaser が darwin・arm64 のバイナリを Release に載せる（[ADR 20261222233703](docs/adr/20261222233703-release-with-tagpr-goreleaser.md)）。

- 既定は patch を上げる。minor・major を上げたいときは、リリース PR に `tagpr:minor`・`tagpr:major` のラベルを付ける。
- 手元で確かめるときは `CGO_ENABLED=0 go run github.com/goreleaser/goreleaser/v2@v2.20.6 release --snapshot --clean`。

## パッケージ

| パッケージ | 役目 |
| --- | --- |
| `internal/agent` | 通知の消化・ボード・会話・ルーティン（Discord とモデルはインターフェース越し） |
| `internal/discordbot` | gateway・取り込み・DM のボタンとモーダル |
| `internal/prompt` | 読み手・内省役・実行・ルーティンに渡す文、本体と運営メンバーの依頼の前提の文、文を組み立てる部品、読み手・内省役の出力の型とスキーマ |
| `internal/claude` | `claude -p --output-format json` の呼び出し（オーナーとの DM の会話は stream-json） |
| `internal/permission` | 権限の確認の MCP サーバー（`--permission-prompt-tool`）と、常駐プロセスへの socket |
| `internal/store` | `state.json` の読み書きと、発言の順序・項目の種類と状態の表示名 |
| `internal/supervisor` | 常駐の親プロセス（子の起動・入れ替え・巻き戻し）と、子とのやり取り |
| `internal/watch` | 常駐プロセスの見張り（停止の判定・再起動・知らせ・画面への送信）と、見張りに渡す状態の型 |
| `internal/schedule` | ルーティンの時刻判定 |
| `internal/sharedfile` | 会話とルーティンが同時に書く `notes.md` と `routines.yaml` の読み書き（版を確かめてから置き換える） |
| `internal/clip` | 文字数で切る処理。`Fit` は印も含めて n 字に収め、`CutAndMark` は n 字で切ったあとに印を足す。`OneLine` は空白を詰めて 1 行にし、200 字で切る |
| `dashboard` | 様子を見る画面（Cloudflare Workers。Go ではなく TypeScript と React） |

依存の向きは `.go-arch-lint.yml` で固定している（[ADR 20261222210631](docs/adr/20261222210631-package-dependencies.md)）。

## コメントと ADR

コードにはコメントを書かない（`mise run lint` が検査する）。なぜそう作ったかは [docs/adr](docs/adr/) に1判断1ファイルで残す（[ADR 20261222210619](docs/adr/20261222210619-no-code-comments.md)）。

- ファイル名は `YYYYMMDDHHMMSS-<短い英語の名前>.md`。時刻は書き始めたときの手元の時刻（`date +%Y%m%d%H%M%S`）。
- 1行目は `# <判断を1文で>`、次に `状態: 採用` を書く。
- 本文は「状況」「判断」「結果」の3節。ほかの ADR はファイルへのリンクで指す（例: `（[20261222210621](20261222210621-permission-prompt-via-dm.md)）`）。
- 判断を変えたら、元の ADR の状態を「置き換え: <新しい ADR へのリンク>」にして、新しい ADR を書く。古い ADR は消さない。
