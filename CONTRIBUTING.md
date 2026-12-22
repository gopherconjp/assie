# 開発に参加する

## 準備

必要なものは [README](README.md#入れ方) と同じです。ツールは `mise install` で揃います。

クローン後に `git config --local core.hooksPath .githooks` を設定する。コミット前は lint、push 前はテストが動く。

## コマンド

```sh
mise run test   # go test -race ./...
mise run lint   # nocomment 入りの golangci-lint・go-arch-lint check・go fix -diff
mise run fmt    # go fix・golangci-lint fmt
mise run e2e    # 本物の claude で権限の確認を通す（利用枠を使う）
mise run eval   # tools/eval/cases/*.yaml の場面で読み手・内省役を動かし、LLM が期待どおりか採点する（利用枠を使う）
mise run generate  # mimic でモックを作り直す
```

## パッケージ

| パッケージ | 役目 |
| --- | --- |
| `internal/agent` | 通知の消化・ボード・会話・ルーティン（Discord とモデルはインターフェース越し） |
| `internal/discordbot` | gateway・取り込み・DM のボタンとモーダル |
| `internal/claude` | `claude -p --output-format json` の呼び出し |
| `internal/permission` | 権限の確認の MCP サーバー（`--permission-prompt-tool`）と、常駐プロセスへの socket |
| `internal/store` | `state.json` の読み書き |
| `internal/schedule` | ルーティンの時刻判定 |

依存の向きは `.go-arch-lint.yml` で固定している（[ADR 0013](docs/adr/0013-package-dependencies.md)）。

## コメントと ADR

コードにはコメントを書かない（`mise run lint` が検査する）。なぜそう作ったかは [docs/adr](docs/adr/) に1判断1ファイルで残す（[ADR 0001](docs/adr/0001-no-code-comments.md)）。

- ファイル名は `NNNN-<短い英語の名前>.md`。番号は最後の番号の次を使う。
- 1行目は `# NNNN <判断を1文で>`、次に `状態: 採用` を書く。
- 本文は「状況」「判断」「結果」の3節。
- 判断を変えたら、元の ADR の状態を「置き換え: NNNN」にして、新しい番号で書く。古い ADR は消さない。
