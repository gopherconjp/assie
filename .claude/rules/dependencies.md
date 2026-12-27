---
paths:
  - "go.mod"
  - "tools/dev/go.mod"
  - ".custom-gcl.yml"
---

# 依存と Go 製の開発ツール

- 依存ライブラリと Go 本体の既知の脆弱性は、CI が `mise run vuln`（govulncheck）で調べる。見つかったら、直った版に上げる（[ADR 20261226113724](../../docs/adr/20261226113724-govulncheck.md)）。
- Go 製の開発ツールは、`go.mod` と `tools/dev/go.mod` の `tool` で版を固定する（[ADR 20261226044201](../../docs/adr/20261226044201-go-tool.md)）。
- golangci-lint の版を上げるときは、`tools/dev/go.mod` と `.custom-gcl.yml` を同じ版にそろえる。
- 本体の `go.mod` にツールを足すときは、配るバイナリに入る依存の版が変わらないかを確かめ、変わるなら `tools/dev/go.mod` に書く。
