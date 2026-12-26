# テストデータは 1 行で書く

状態: 採用

## 状況

table-driven test の test case や `want` に、1 行のものと数行に分けたものが混ざっていた。分けて書くと縦に伸び、test case どうしの違いを見比べにくい。

## 判断

- `_test.go` では、入力データも `want` も、composite literal 全体を 1 行で書く。中に struct や slice を持つものも同じ。
- table-driven test の table など、`for … range` で回す composite literal は、1 要素を 1 行で書く。
- 複数行の function literal・raw string literal を含むものと、関数の値を並べるもの（mock など）は、行を分けてよい。
- 長い行もそのままにする。
- golangci-lint の module plugin `onelinetestdata`（`tools/lint/onelinetestdata`）で確かめる。生成したファイルは対象にしない。

## 結果

- test case を足すと 1 行増えるだけになり、差分でも見比べやすい。
- 値が多い struct では行が長くなる。読みにくいときは、変わる値だけを table に置き、残りはループの中で組み立てる。
