# 実行ファイルの版は Go のビルド情報から出す

状態: 採用

## 状況

入れた `assie` の版を確かめる手段が、常駐プロセスに尋ねる `assie status` しかなかった。常駐が止まっていると使えず、入れ直したあとの実行ファイルと、動いている常駐の版の違いも分からない。

## 判断

- `assie version` は、動かした実行ファイルの版だけを 1 行で出す。常駐プロセスに尋ねず、設定も読まない。
- 版は `runtime/debug` のビルド情報（`Main.Version`）から取る。`go install` ではモジュールの版、Git のチェックアウトでの `go build` と GoReleaser では、Go がタグとコミットから決めた版が入る。`-ldflags` では埋め込まない。ビルドの方法ごとに版の出どころが分かれ、食い違うため。
- タグのないコミットは擬似バージョン、未コミットの変更があれば `+dirty` が付いたまま出す。版が入らないビルドは、Go の印の `(devel)` か `unknown` を出し、近いタグで補わない。
- `assie --version` は足さない。`routines add` や `notes edit` の `--version` は読んだファイルの版を渡すフラグなので、意味が紛らわしい。

## 結果

- `.goreleaser.yaml` は変えない。snapshot ビルドで出る版は、GoReleaser が付ける snapshot の名前ではなく、Go が決めた版になる。
- `-buildvcs=false` や Git のないソースからのビルドでは、版が分からない。
