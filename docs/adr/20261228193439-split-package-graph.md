# パッケージの依存の図から、pkg と tools を別の図に分ける

状態: 採用

## 状況

`docs/packages.svg` は、ほかの経路でたどれる依存を省いて描いている（[20261228142211](20261228142211-thin-package-graph.md)）。それでも、どこからでも使う `internal/pkg` と、本体を外から使う `tools` への矢印が混ざり、`app` と `adapter` のつながりを読み取りにくい。

## 判断

- 図を 2 枚に分ける。`docs/packages.svg` には本体（`main`・`cmd`・`app`・`adapter`）の間の依存を、`docs/packages-pkg-tools.svg` には、どちらかの端が `pkg` か `tools` の依存を描く。
- 依存は、分ける前に全体で間引く。矢印は、必ずどちらか 1 枚に出る。
- `mise run graph` は 2 枚とも描き、`lint:graph` は 2 枚とも確かめる。

## 結果

- 59 本の矢印は、本体の 47 本と、`pkg`・`tools` の 12 本に分かれる。
- `pkg` か `tools` の依存を変えたときは、本体の図は変わらない。
