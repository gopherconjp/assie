# バイナリは tagpr と GoReleaser で Release に載せ、go install か mise で入れる

状態: 採用

## 状況

これまでは `go install ...@latest` で入れ、更新のたびに入れ直して常駐を手で再起動していた。タグがないので、動いているのがどのコミットかも分からなかった。

## 判断

- main への push で tagpr がリリース PR を作る。リリース PR のマージでタグが付いたら、同じ job で GoReleaser が Release を作る。GITHUB_TOKEN で付けたタグは別の workflow を起動しないので、job を分けない。
- バージョンはファイルに持たず、タグだけで決める（`versionFile = -`）。バイナリの版は Go のビルド情報から出す（[20261223224625](20261223224625-version-from-build-info.md)）。
- 配るのは darwin・arm64 だけ。cgo を使わないので ubuntu の runner でクロスコンパイルする。
- 入れ方は `go install` と mise の github backend の 2 つにする。リポジトリは public なので、どちらも設定なしでタグのバージョンを入れられる。

## 結果

- 更新は入れ直しと `launchctl kickstart` の 2 行で済む。mise で入れれば Go の環境は要らない。
- mise で入れたバイナリはバージョンごとに置き場所が変わるので、launchd からは mise の `installs/.../latest` にある実行ファイルを起動する。shim だと、本体が打つコマンドのパスに版が入り、`allowed_tools` の許可が更新のたびに外れる。
- tagpr が PR を作るので、リポジトリか org の設定で「Allow GitHub Actions to create and approve pull requests」を有効にする必要がある。
- GITHUB_TOKEN で作ったリリース PR では、ほかの workflow が動かない。main の ruleset が求める lint と test のチェックが付かないので、リリース PR はリポジトリの管理者が bypass してマージする。
