---
paths:
  - "**/*_test.go"
  - "**/testdata/fuzz/**"
  - "**/testdata/pbt/**"
---

# テスト

## ファズテスト

普段のテストではシードと `testdata/fuzz` の入力だけを確かめる。新しい入力は CI が毎日 `mise run fuzz` で探し、失敗した入力を artifact の `fuzz-failures` に残す。リポジトリの同じ場所に置いて、修正と一緒にコミットする（[ADR 20261226133326](../../docs/adr/20261226133326-fuzz-daily.md)）。

## プロパティベーステスト

操作の順番は、[pbt](https://github.com/ymotongpoo/pbt) で確かめる。普段のテストは毎回同じ順番と `testdata/pbt` の失敗例を試し、新しい順番は CI が毎日 `mise run pbt` で探す。失敗した順番は artifact の `pbt-failures` に残るので、ファズテストと同じように、修正と一緒にコミットする（[ADR 20261226210538](../../docs/adr/20261226210538-property-based-testing.md)）。

- テストを足したり、操作や合格の条件を変えたりしたら、守りたい処理を 1 つずつ壊した複製で動かし、テストが落ちることを確かめる。通ったままなら、操作・合格の条件・試す順番の数のどれかが足りない。テストだけを変えた PR では mutation testing が試す行がなく、見逃しに気付けない。
- pbt を使うパッケージを増やすときは、`internal/adapter/discord/bot_test.go` と同じように、`init` で `pbt.seed` の既定値を固定する。書かないと、普段のテストが毎回違う順番になる。
