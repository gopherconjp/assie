# 開発に参加する

## 準備

必要なものは [README](README.md#入れ方) と同じです。Go は `mise install` で入ります。Go 製の開発ツールは `go.mod` と `tools/dev/go.mod` の `tool` で版を固定していて、初めて使うときにビルドされます（[ADR 20261226044201](docs/adr/20261226044201-go-tool.md)）。

クローン後に `git config --local core.hooksPath .githooks` を設定する。コミット前は lint、push 前はテストが動く。 PR では CI（`.github/workflows/ci.yml`）でも lint とテストが動き、通らないと main にマージできない。

Go のコードを変えた PR には、mutation testing の結果がコメントで付く。変わった行のうちテストが見逃した書き換えが「直すところ」に並ぶので、必要なものにテストを足す。スコアが低くてもマージは止めない（[ADR 20261223094500](docs/adr/20261223094500-mutation-testing-comment.md)）。

依存ライブラリと Go 本体の既知の脆弱性は、CI が `mise run vuln`（govulncheck）で調べる。見つかったら、直った版に上げる（[ADR 20261226113724](docs/adr/20261226113724-govulncheck.md)）。

ファズテストは、普段のテストではシードと `testdata/fuzz` の入力だけを確かめる。新しい入力は CI が毎日 `mise run fuzz` で探し、失敗した入力を artifact の `fuzz-failures` に残す。リポジトリの同じ場所に置いて、修正と一緒にコミットする（[ADR 20261226133326](docs/adr/20261226133326-fuzz-daily.md)）。

操作の順番は、プロパティベーステスト（[pbt](https://github.com/ymotongpoo/pbt)）で確かめる。普段のテストは毎回同じ順番と `testdata/pbt` の失敗例を試し、新しい順番は CI が毎日 `mise run pbt` で探す。失敗した順番は artifact の `pbt-failures` に残るので、ファズテストと同じように、修正と一緒にコミットする（[ADR 20261226210538](docs/adr/20261226210538-property-based-testing.md)）。

プロパティベーステストを足したり、操作や合格の条件を変えたりしたら、守りたい処理を 1 つずつ壊した複製で動かし、テストが落ちることを確かめる。通ったままなら、操作・合格の条件・試す順番の数のどれかが足りない。テストだけを変えた PR では mutation testing が試す行がなく、見逃しに気付けない。

GitHub Actions で使う action は、`uses:` に版のタグを書き、コミットを `.github/workflows/actions.lock` で固定する。`uses:` を変えたら `mise run actions-lock` で作り直し、一緒にコミットする（`gh auth login` が要る。[ADR 20261226042901](docs/adr/20261226042901-actions-lock.md)）。

## コマンド

`mise tasks` で一覧と説明を見られる。GitHub Actions に関するタスクは `.github/tasks.toml`、ほかは `mise.toml` に置き、説明は `description` に書く。

## リリース

main にマージすると、tagpr が次のバージョンのリリース PR を作るか更新する。リリース PR をマージするとタグが付き、同じ workflow で GoReleaser が darwin・arm64 のバイナリを Release に載せる（[ADR 20261222233703](docs/adr/20261222233703-release-with-tagpr-goreleaser.md)）。

- 既定は patch を上げる。minor・major を上げたいときは、リリース PR に `tagpr:minor`・`tagpr:major` のラベルを付ける。
- 手元で確かめるときは `CGO_ENABLED=0 go run github.com/goreleaser/goreleaser/v2@v2.20.6 release --snapshot --clean`。

## パッケージ

`main.go` から `cmd`（コマンドの定義）を呼び、処理は `internal` に置く（[ADR 20261226110700](docs/adr/20261226110700-group-internal-by-role.md)）。

- `internal/app`: assie 自身のこと。直下のファイルは部品の組み立てと起動
- `internal/adapter`: 外の相手（Claude・Discord）とのつなぎ
- `internal/pkg`: assie のことも外の相手も知らない共通の部品

依存の向きは `.go-arch-lint.yml` で固定している（[ADR 20261222210631](docs/adr/20261222210631-package-dependencies.md)）。部品の名前は `internal/` を除いたパスを `.` で区切って書き、中に別の部品があれば自分の名前を重ねる（`app.assistant.assistant`）。変えたら `mise run graph` で図を描き直す（[ADR 20261226114235](docs/adr/20261226114235-package-graph.md)）。

![パッケージの依存の向き](docs/packages.svg)

## コメントと ADR

コードにはコメントを書かない（`mise run lint` が検査する）。なぜそう作ったかは [docs/adr](docs/adr/) に1判断1ファイルで残す（[ADR 20261222210619](docs/adr/20261222210619-no-code-comments.md)）。

- ファイル名は `YYYYMMDDHHMMSS-<短い英語の名前>.md`。時刻は書き始めたときの手元の時刻（`date +%Y%m%d%H%M%S`）。
- 1行目は `# <判断を1文で>`、次に `状態: 採用` を書く。
- 本文は「状況」「判断」「結果」の3節。ほかの ADR はファイルへのリンクで指す（例: `（[20261222210621](20261222210621-permission-prompt-via-dm.md)）`）。
- 判断を変えたら、元の ADR の状態を「置き換え: <新しい ADR へのリンク>」にして、新しい ADR を書く。古い ADR は消さない。
