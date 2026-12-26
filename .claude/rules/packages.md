---
paths:
  - "**/*.go"
  - ".go-arch-lint.yml"
---

# パッケージ

`main.go` から `cmd`（コマンドの定義）を呼び、処理は `internal` に置く（[ADR 20261226110700](../../docs/adr/20261226110700-group-internal-by-role.md)）。

- `internal/app`: assie 自身のこと。直下のファイルは部品の組み立てと起動
- `internal/adapter`: 外の相手（Claude・Discord）とのつなぎ
- `internal/pkg`: assie のことも外の相手も知らない共通の部品

`.go-arch-lint.yml` の部品の名前は、`internal/` を除いたパスを `.` で区切って書き、中に別の部品があれば自分の名前を重ねる（`app.assistant.assistant`）。依存の向きの理由は [ADR 20261222210631](../../docs/adr/20261222210631-package-dependencies.md) にある。
