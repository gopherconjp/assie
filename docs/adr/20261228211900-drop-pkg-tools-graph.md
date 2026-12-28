# internal/pkg と tools の依存の図をなくす

状態: 採用

## 状況

パッケージの依存の図は、全体・`internal/app/assistant` の中・`internal/pkg` と `tools` の 3 枚に分けていた（[20261228193439](20261228193439-split-package-graph.md)）。

3 枚目の矢印は、どこからでも使う `internal/pkg` に向かうものと、本体を外から使う `tools/eval` から出るものだけで、本体のつくりをつかむ役に立たない。ほかの経路でたどれる依存も描くと（[20261228211227](20261228211227-draw-every-dependency.md)）、矢印は 30 本になり、横にも長い。

## 判断

- `docs/packages-pkg-tools.svg` をなくし、図は全体と `assistant` の中の 2 枚にする。
- どちらかの端が `internal/pkg` か `tools` の依存は、どの図にも描かない。
- `go-arch-lint check` は、これまでどおり `internal/pkg` と `tools` の依存も検査する。

## 結果

- `internal/pkg` のパッケージがどこから使われているかは、`.go-arch-lint.yml` を見る。
- `internal/pkg` と `tools` の依存だけを変えたときは、図を描き直さなくてよい。
