# 保存する型と claude に頼む型も、役割ごとの struct を埋め込んで分ける

状態: 採用

## 状況

struct のフィールドは 15 個までにしているが、`Request`・`Event`・`Question`・`State` は、`claude` のフラグや保存する JSON の形と揃えるために、`//nolint:structsize` で外していた（[20261226221700](20261226221700-limit-struct-fields.md)）。外した struct は、さらに増えても指摘されない。

埋め込んだ struct の項目は、JSON では外側の項目と同じ並びに書かれる。Go 1.27 からは、struct のリテラルにも直接書ける。そのため、型を分けても、JSON の形と使う側の書き方は変わらない。

## 判断

- 4 つの struct を、次の役割で分けて埋め込む。項目の名前は変えない。

  | struct | 埋め込む struct |
  | --- | --- |
  | `store.Event` | `Retries`（消化のやり直し） |
  | `store.Question` | `Requester`（尋ねるきっかけになった依頼）・`Answer`（答え） |
  | `store.State` | `Conversations`（会話の続き）・`Routines`（ルーティンの進み）・`Overrides`（設定ファイルの値からの切り替え） |
  | `ai.Request` | `Rights`（使える道具と許可）・`Sources`（読み込む設定）・`Process`（動かし方） |

- `structsize` の例外はなくす。
- `state.json` の形が変わらないことは、`store` のテストで確かめる。

## 結果

- `State` などに項目を足すと、15 個を超えたところでリンターが止める。足す前に、合う役割の struct を探す。
- 埋め込む struct どうしで項目の名前や JSON の名前が重なると、JSON に書かれなくなる。項目を足すときは、`store` のテストにも足す。
