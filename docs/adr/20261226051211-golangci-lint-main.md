# golangci-lint は自前の main でリンターと一緒にビルドする

状態: 採用

## 状況

`tools/lint` のリンターは `golangci-lint custom` で組み込んでいた。`custom` は golangci-lint のリポジトリを clone してもう一度ビルドするので、`custom` を動かすためのビルドと合わせて 2 回ビルドになる。版は `go.mod` と `.custom-gcl.yml` の 2 か所に書き、実際に使うほうの依存は手元の `go.sum` で確かめられなかった。

## 判断

- `tools/lint/main.go` に、golangci-lint の `pkg/commands` を呼び、`tools/lint` のリンターを import する `main` を置く。`mise run lint-build` は `go build` だけで `bin/golangci-lint-custom` を作る。`.custom-gcl.yml` は消す。
- 版は `tools/lint/go.mod` だけに書く。`tools/dev/go.mod` に置かないのは、`-modfile` で使うとリポジトリのルートが基準になり、`tools/lint` を指す `replace` の相対パスが `go build` と食い違うため。
- 版の表示は `(devel)` で固定する。このとき golangci-lint は、キャッシュのキーに実行ファイルのハッシュを使う。リンターを直すと前の結果が使われなくなるので、`cache clean` は要らない。コミットのたびにハッシュが変わらないように、`-buildvcs=false` を付けて git の情報を埋め込まない。
- `mise run test` は `tools/lint` のすぐ下のディレクトリ（`./*/`）だけを対象にする。`main` にはテストがないが、含めると golangci-lint 全体をダウンロードしてビルドするので、CI の test が延びる。`main` をビルドできるかは `mise run lint` で分かる。

## 結果

- リンターを足すときは、`tools/lint/main.go` の import にも足す。
- `pkg/commands` は使い方が約束された API ではないので、golangci-lint を上げたときに `main` を直すことがある。
- `bin/golangci-lint-custom version` には golangci-lint の版が出ない。版は `tools/lint/go.mod` で見る。
