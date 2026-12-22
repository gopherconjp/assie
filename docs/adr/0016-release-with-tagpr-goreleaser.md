# 0016 バイナリは tagpr と GoReleaser で Release に載せ、go install か mise で入れる

状態: 採用

## 状況

これまでは `go install ...@latest` で入れ、更新のたびに入れ直して常駐を手で再起動していた。タグがないので、動いているのがどのコミットかも分からなかった。

## 判断

- main への push で tagpr がリリース PR を作る。リリース PR のマージでタグが付いたら、同じ job で GoReleaser が Release を作る。GITHUB_TOKEN で付けたタグは別の workflow を起動しないので、job を分けない。
- バージョンはファイルに持たず、タグだけで決める（`versionFile = -`）。バイナリには `-X main.version` で埋め込み、`discord-agent version` と起動時のログに出す。`go install` で入れたときはビルド情報のバージョンを使う。
- 配るのは darwin の arm64・amd64 だけ。cgo を使わないので ubuntu の runner でクロスコンパイルする。
- 入れ方は `go install` と mise の github backend の 2 つにする。リポジトリは private のままにする。`go install` は `GOPRIVATE` と SSH での取得を設定すれば、タグのバージョンで入る。mise は `gh` のトークンを読むので、Release を取るのに設定が増えない。

## 結果

- 更新は入れ直しと `launchctl kickstart` の 2 行で済む。mise で入れれば Go の環境は要らない。
- mise で入れたバイナリはバージョンごとに置き場所が変わるので、launchd からは shim を起動する。このときシステム設定の「ログイン項目」には mise と出る。
- tagpr が PR を作るので、リポジトリか org の設定で「Allow GitHub Actions to create and approve pull requests」を有効にする必要がある。
- GITHUB_TOKEN で作ったリリース PR では、ほかの workflow が動かない。
