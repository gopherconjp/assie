# 開発に参加する

## 準備

必要なものは [README](README.md#入れ方) と同じです。ツールは `mise install` で揃います。

クローン後に `git config --local core.hooksPath .githooks` を設定する。コミット前は lint、push 前はテストが動く。 PR では CI（`.github/workflows/ci.yml`）でも lint とテストが動き、通らないと main にマージできない。

Go のコードを変えた PR には、mutation testing の結果がコメントで付く。変わった行のうちテストが見逃した書き換えが「直すところ」に並ぶので、必要なものにテストを足す。スコアが低くてもマージは止めない（[ADR 20261223094500](docs/adr/20261223094500-mutation-testing-comment.md)）。

## コマンド

```sh
mise run test   # go test -race ./...
mise run lint   # nocomment・onetest・testpair 入りの golangci-lint・go-arch-lint check・go fix -diff
mise run fmt    # go fix・golangci-lint fmt
mise run mutation  # origin/main から変わったファイルで mutation testing（gomu）を動かし、結果を bin/mutation/comment.md に書く
mise run mutation:package internal/clip  # 1 つのパッケージだけ mutation testing を動かす
mise run e2e    # 本物の claude で、権限の確認・作業中に届いた DM への返事・メンバーの依頼の制限を通す（利用枠を使う）
mise run eval   # tools/eval/cases/*.yaml の場面で読み手・内省役を動かし、LLM が期待どおりか採点する（利用枠を使う）
mise run generate  # mimic でモックを作り直す
```

様子を見る画面は [assie-dashboard](https://github.com/rin2yh/assie-dashboard) にある。見張りが送る状態の見本は `internal/watch/testdata/report.json` で、`assie-dashboard` の `test/report.json` と同じ中身にする。形を変えるときは両方を直す。

## リリース

main にマージすると、tagpr が次のバージョンのリリース PR を作るか更新する。リリース PR をマージするとタグが付き、同じ workflow で GoReleaser が darwin・arm64 のバイナリを Release に載せる（[ADR 20261222233703](docs/adr/20261222233703-release-with-tagpr-goreleaser.md)）。

- 既定は patch を上げる。minor・major を上げたいときは、リリース PR に `tagpr:minor`・`tagpr:major` のラベルを付ける。
- 手元で確かめるときは `CGO_ENABLED=0 go run github.com/goreleaser/goreleaser/v2@v2.20.6 release --snapshot --clean`。

## パッケージ

`main.go` から `cmd`（コマンドの定義）を呼び、処理は `internal` の各パッケージに置く。

依存の向きは `.go-arch-lint.yml` で固定している（[ADR 20261222210631](docs/adr/20261222210631-package-dependencies.md)）。

## コメントと ADR

コードにはコメントを書かない（`mise run lint` が検査する）。なぜそう作ったかは [docs/adr](docs/adr/) に1判断1ファイルで残す（[ADR 20261222210619](docs/adr/20261222210619-no-code-comments.md)）。

- ファイル名は `YYYYMMDDHHMMSS-<短い英語の名前>.md`。時刻は書き始めたときの手元の時刻（`date +%Y%m%d%H%M%S`）。
- 1行目は `# <判断を1文で>`、次に `状態: 採用` を書く。
- 本文は「状況」「判断」「結果」の3節。ほかの ADR はファイルへのリンクで指す（例: `（[20261222210621](20261222210621-permission-prompt-via-dm.md)）`）。
- 判断を変えたら、元の ADR の状態を「置き換え: <新しい ADR へのリンク>」にして、新しい ADR を書く。古い ADR は消さない。
