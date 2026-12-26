# struct のフィールドは 15 個までにし、リンターで数える

状態: 採用

## 状況

`Assistant` が 33 個、`Bot` が 30 個のフィールドを持つまでに育っていた。フィールドの多い struct は、いくつもの役割を抱えていることが多く、どのメソッドがどのフィールドを使うのか追いにくい。1 つずつ足されるので、レビューでは増えすぎに気づきにくい。

golangci-lint に、struct のフィールドの数を制限するリンターはない。revive の `max-public-structs` は 1 ファイルの公開 struct の数、gocritic の `hugeParam` は値渡しする引数の大きさを見るもの。

## 判断

- golangci-lint の module plugin `structsize`（`tools/lint/structsize`）が、フィールドが 15 個を超える struct を見つける。
- `a, b int` は 2 個、埋め込みは 1 個と数える。入れ子の無名 struct は、外側では 1 個と数え、中は別の struct として数える。
- 15 個は、決めたときの struct の大きさから選んだ。テスト以外で超えるのは 7 つで、その次に大きいものは 13 個だった。
- `_test.go` も対象にする。
- 超えてよい struct は `//nolint:structsize // <理由>` で外す。決めたときに超えていた 7 つは次のとおり。

  | struct | 外す理由 |
  | --- | --- |
  | `Assistant`・`exchange`・`Bot` | 役割ごとに分ける予定。分けたら `//nolint` を消す |
  | `Request` | `claude` コマンドのフラグと並べている |
  | `Event`・`Question`・`State` | 保存する JSON の形と揃えている |

## 結果

- 新しい struct は、15 個を超える前に型を分ける。
- `//nolint` で外した struct は、さらに増えても指摘されないので、レビューで見る。
- フィールドを別の struct にまとめて埋め込むだけでも上限に収まる。役割で分かれているかはレビューで見る。
