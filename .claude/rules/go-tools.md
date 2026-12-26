---
paths:
  - "go.mod"
  - "tools/dev/go.mod"
  - ".custom-gcl.yml"
---

# Go 製の開発ツール

理由は [ADR 20261226044201](../../docs/adr/20261226044201-go-tool.md) にある。

- golangci-lint の版を上げるときは、`tools/dev/go.mod` と `.custom-gcl.yml` を同じ版にそろえる。
- 本体の `go.mod` にツールを足すときは、配るバイナリに入る依存の版が変わらないかを確かめ、変わるなら `tools/dev/go.mod` に書く。
