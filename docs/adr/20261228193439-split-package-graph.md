# パッケージの依存の図を、全体・assistant の中・pkg と tools の 3 枚に分ける

状態: 採用（図に描く依存の範囲は [20261228211227](20261228211227-draw-every-dependency.md) で、図の枚数は [20261228211900](20261228211900-drop-pkg-tools-graph.md) で変えた）

## 状況

`docs/packages.svg` は、ほかの経路でたどれる依存を省いて描いている（[20261228142211](outdated/20261228142211-thin-package-graph.md)）。それでも 59 本の矢印があり、全体のつながりを読み取りにくい。どこからでも使う `internal/pkg` と、本体を外から使う `tools` への矢印が混ざるうえ、残る矢印の多くは `internal/app/assistant` の中から出ている。

## 判断

- 図を 3 枚に分ける。
  - `docs/packages.svg`: 全体。`main`・`cmd`・`app`・`adapter` の間の依存を描き、`internal/app/assistant` とその中のパッケージは 1 つの箱にまとめる。
  - `docs/packages-assistant.svg`: 両端が `internal/app/assistant` か、その中のパッケージの依存。
  - `docs/packages-pkg-tools.svg`: どちらかの端が `pkg` か `tools` の依存。
- 依存は、分ける前に全体で間引く。
- `mise run graph` は 3 枚とも描き、`lint:graph` は 3 枚とも確かめる。

## 結果

- 矢印は、全体が 14 本、`assistant` の中が 25 本、`pkg` と `tools` が 12 本になる。
- `assistant` の中のどのパッケージが `config` や `store` などの外のパッケージを使うかは、図からは分からない。`.go-arch-lint.yml` を見る。
