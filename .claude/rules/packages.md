---
paths:
  - "**/*.go"
  - ".go-arch-lint.yml"
---

# パッケージの置き場所

`main.go` から `cmd`（コマンドの定義）を呼び、処理は `internal` に置く（[ADR 20261226110700](../../docs/adr/20261226110700-group-internal-by-role.md)）。常駐するコマンドの起動と終了の手順は、`cmd/daemon`・`cmd/worker`・`cmd/watch` に置く（[ADR 20261228202752](../../docs/adr/20261228202752-entry-packages-in-cmd.md)）。

- `internal/app`: assie 自身のこと。直下にはファイルを置かず、中のパッケージに分ける
- `internal/adapter`: 外の相手（Claude・Discord）とのつなぎ
- `internal/pkg`: assie にも外の相手にも固有でない、共通の部品

`.go-arch-lint.yml` の部品の名前は、`internal/` を除いたパスを `.` で区切って書き、中に別の部品があれば自分の名前を重ねる（`app.assistant.assistant`）。
