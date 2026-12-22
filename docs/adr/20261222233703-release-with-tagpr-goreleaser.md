# バイナリは tagpr と GoReleaser で Release に載せ、go install か mise で入れる

状態: 採用

## 状況

これまでは `go install ...@latest` で入れ、更新のたびに入れ直して常駐を手で再起動していた。タグがないので、動いているのがどのコミットかも分からなかった。

## 判断

- main への push で tagpr がリリース PR を作る。リリース PR のマージでタグが付いたら、同じ job で GoReleaser が Release を作る。GITHUB_TOKEN で付けたタグは別の workflow を起動しないので、job を分けない。
- バージョンはファイルに持たず、タグだけで決める（`versionFile = -`）。バイナリにバージョンを出す仕組みは、使う場面が出るまで持たない。
- 配るのは darwin・arm64 だけ。cgo を使わないので ubuntu の runner でクロスコンパイルする。
- 入れ方は `go install` と mise の github backend の 2 つにする。リポジトリは private のままにする。`go install` は `GOPRIVATE` と SSH での取得を設定すれば、タグのバージョンで入る。mise は `github.credential_command` に `gh auth token` を入れ、`use_versions_host` を切れば、private の Release を取れる。既定ではバージョンをまず mise-versions.jdx.dev に問い合わせ、private のリポジトリは 404 になる。

## 結果

- 更新は入れ直しと `launchctl kickstart` の 2 行で済む。mise で入れれば Go の環境は要らない。
- mise で入れたバイナリはバージョンごとに置き場所が変わるので、launchd からは mise が付け替える `latest` のリンクを起動する。shim を起動すると、システム設定の「ログイン項目」には mise の署名者の名前（Jeffrey Dickey）が出る。
- tagpr が PR を作るので、リポジトリか org の設定で「Allow GitHub Actions to create and approve pull requests」を有効にする必要がある。
- GITHUB_TOKEN で作ったリリース PR では、ほかの workflow が動かない。
