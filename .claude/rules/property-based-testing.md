---
paths:
  - "**/*_test.go"
---

# プロパティベーステスト

pbt（`go.ymotongpoo.com/pbt`）を使うテストだけに当てはまる。

- テストを足したり、操作や合格の条件を変えたりしたら、守りたい処理を 1 つずつ壊した複製で動かし、テストが落ちることを確かめる。通ったままなら、操作・合格の条件・試す順番の数のどれかが足りない。テストだけを変えた PR では mutation testing が試す行がなく、見逃しに気付けない。
- pbt を使うパッケージを増やすときは、`internal/adapter/discord/bot_test.go` と同じように、`init` で `pbt.seed` の既定値を固定する。書かないと、普段のテストが毎回違う順番になる（[ADR 20261226210538](../../docs/adr/20261226210538-property-based-testing.md)）。
