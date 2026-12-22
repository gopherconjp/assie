# 0016 バイナリは tagpr と GoReleaser で Release に載せ、gh で取る

状態: 採用

## 状況

これまでは `go install ...@latest` で入れ、更新のたびに入れ直して常駐を手で再起動していた。リポジトリは private なので、`go install` には `GOPRIVATE` と SSH での取得の設定が要る。動いているのがどのコミットかも分からなかった。

## 判断

- main への push で tagpr がリリース PR を作る。リリース PR のマージでタグが付いたら、同じ job で GoReleaser が Release を作る。GITHUB_TOKEN で付けたタグは別の workflow を起動しないので、job を分けない。
- バージョンはファイルに持たず、タグだけで決める（`versionFile = -`）。バイナリには `-X main.version` で埋め込み、`discord-agent version` と起動時のログに出す。`go install` で入れたときはビルド情報のバージョンを使う。
- 配るのは darwin の arm64・amd64 だけ。cgo を使わないので ubuntu の runner でクロスコンパイルする。
- アーカイブ名にバージョンを入れない（`discord-agent_darwin_arm64.tar.gz`）。取る側は `gh release download --pattern` で名前を固定できる。
- private のまま、取得は `gh release download` に寄せる。本体がもともと `gh` を使い、ログインも済んでいるので、トークンの設定が増えない。

## 結果

- 入れ方と更新が `gh release download` と `launchctl kickstart` の 2 行で済み、Go の環境が要らなくなる。
- tagpr が PR を作るので、リポジトリか org の設定で「Allow GitHub Actions to create and approve pull requests」を有効にする必要がある。
- GITHUB_TOKEN で作ったリリース PR では、ほかの workflow が動かない。
