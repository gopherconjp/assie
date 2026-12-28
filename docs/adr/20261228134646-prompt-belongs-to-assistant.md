# モデルに渡す文は assistant の下に置く

状態: 採用（`permission` への依存は [20261228145348](20261228145348-approval-types-in-app.md) でなくした）

## 状況

`prompt` は `internal/adapter/claude` の下に置いていた（[20261226110700](20261226110700-group-internal-by-role.md)）。

中身は、読み手と内省役への指示、行動原則、ボードの操作の形など、assie 自身の決めごとである。`store` の型を使い、`claude` コマンドの呼び方は知らない。`claude` からも使われていない。

そのため、`assistant` とその下のパッケージが `adapter` に依存する線が増え、`prompt` から `store` へ戻る線もできていた。

## 判断

- `prompt` を `internal/app/assistant/prompt` に置く。モデルに何を伝えるかは assie 自身のことなので `app` に、`claude` コマンドをどう呼ぶかは `adapter/claude` に分ける。
- パッケージの名前、関数、モデルに渡す文は変えない。
- `assistant` から `claude`・`permission` への依存は残す。`claude` の実行は `claude.Runner`、許可の問い合わせは `permission.Asker` で差し替えられる。インターフェースと型を `assistant` の側に移すかは、別に決める。

## 結果

- `app` と `adapter` の間で `prompt` に関わる依存は、`discord` から `prompt` への 1 本だけになり、向きは `adapter` から `app` に揃う。
- `app` から `adapter` への依存は、`claude`・`permission`・`discord` に対するものだけになる。
