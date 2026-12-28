# パッケージの依存の図は、全体の 1 枚だけにする

状態: 採用

## 状況

パッケージの依存の図は、全体・`internal/app/assistant` の中・`internal/pkg` と `tools` の 3 枚に分けていた（[20261228193439](outdated/20261228193439-split-package-graph.md)）。図は、たまに見て全体のつながりをつかむために使う。

ほかの経路でたどれる依存も描くと（[20261228211227](20261228211227-draw-every-dependency.md)）、全体のほかの 2 枚から読み取れることは少ない。

- `assistant` の中: 32 本の矢印のうち 14 本は、`assistant` が中のパッケージすべてを使うことを表すだけになる。残りは、機能のパッケージが `talk` や `prompt` などの共通の部品を使うことを表す。
- `internal/pkg` と `tools`: 30 本の矢印は、どこからでも使う `internal/pkg` に向かうものと、本体を外から使う `tools/eval` から出るものだけになる。

## 判断

- 図は `docs/packages.svg` の 1 枚だけにする。`main`・`cmd`・`app`・`adapter` の間の依存を描く。
- `internal/app/assistant` とその中のパッケージは、1 つの箱にまとめる。
- どちらかの端が、`internal/pkg`・`tools` か、名前が `test` で終わるテスト用のパッケージの依存は描かない。同じ箱の中の依存も描かない。
- `go-arch-lint check` は、これまでどおりすべての依存を検査する。

## 結果

- `assistant` の中のつながりと、`internal/pkg` がどこから使われているかは、`.go-arch-lint.yml` を見る。
- 図に描かない依存だけを変えたときは、図を描き直さなくてよい。
