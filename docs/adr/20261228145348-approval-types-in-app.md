# 許可を尋ねる型は app に置き、adapter が合わせる

状態: 採用

## 状況

`app` は `adapter` に依存し、`adapter` も `app` に依存している。`discord` は `assistant` が決めたインターフェースに合わせるが、`claude` とその下の `permission` は、自分で決めた型を `assistant` に使わせている（[20261226110700](20261226110700-group-internal-by-role.md)）。

`assistant` が `permission` から使うのは、許可を尋ねる型（`Request`・`Decision`・`Asker`）と、MCP サーバーの名前だけである。`discord` も、同じ型のためだけに `permission` に依存していた。

## 判断

- `app` から `adapter` への依存は、部品を組み立てる `internal/app` だけに絞っていく。`app` が要る型とインターフェースは `app` に置き、`adapter` が合わせる。
- はじめに、許可を尋ねる型と、MCP サーバー・コマンド・引数・道具の名前を `internal/app/assistant/approval` に置く。
- MCP サーバーの中身と、claude に返す JSON は、`adapter/claude/permission` に残す。
- `assistant` ではなく別のパッケージにする。型だけを使う側が、`assistant` 全体に依存しなくて済む。
- `claude` の `Runner` などは、この判断に沿って別の変更で移す。

## 結果

- `assistant` と `discord` は `permission` に依存しない。
- `assistant`・`digest`・`limit`・`setting` から `claude` への依存は、まだ残る。
