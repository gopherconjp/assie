# 開発に参加する

## 準備

必要なものは [README](README.md#入れ方) と同じです。Go は `mise install` で入ります。Go 製の開発ツールは `go.mod` と `tools/dev/go.mod` の `tool` で版を固定していて、初めて使うときにビルドされます（[ADR 20261226044201](docs/adr/20261226044201-go-tool.md)）。

クローン後に `git config --local core.hooksPath .githooks` を設定する。コミット前は lint、push 前はテストが動く。 PR では CI（`.github/workflows/ci.yml`）でも lint とテストが動き、通らないと main にマージできない。

Go のコードを変えた PR には、mutation testing の結果がコメントで付く。変わった行のうちテストが見逃した書き換えが「直すところ」に並ぶので、必要なものにテストを足す。スコアが低くてもマージは止めない（[ADR 20261223094500](docs/adr/20261223094500-mutation-testing-comment.md)）。

## コマンド

`mise tasks` で一覧と説明を見られる。

## リリース

main にマージすると、tagpr が次のバージョンのリリース PR を作るか更新する。リリース PR をマージするとタグが付き、同じ workflow で GoReleaser が darwin・arm64 のバイナリを Release に載せる（[ADR 20261222233703](docs/adr/20261222233703-release-with-tagpr-goreleaser.md)）。

- 既定は patch を上げる。minor・major を上げたいときは、リリース PR に `tagpr:minor`・`tagpr:major` のラベルを付ける。
- 手元で確かめるときは `CGO_ENABLED=0 go run github.com/goreleaser/goreleaser/v2@v2.20.6 release --snapshot --clean`。

## 触るファイルごとの決まり

[.claude/rules](.claude/rules/) にある。Claude Code は自動で読む。ほかの人とエージェントは、触る前に読む。

## パッケージの依存

![パッケージの依存の向き](docs/packages.svg)
