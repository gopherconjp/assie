# adapter の部品は cmd で作り、app に渡す

状態: 採用（起動や終了の手順の置き場所は [20261228202752](20261228202752-entry-packages-in-cmd.md) で変えた）

## 状況

`app` のうち `adapter` に依存するのは `internal/app` だけになっていた（[20261228191330](20261228191330-claude-machine.md)）。直下で部品を組み立てる決まり（[20261226110700](20261226110700-group-internal-by-role.md)）による例外で、`internal/app` は、起動や終了の順番と、どの `adapter` を使うかの両方を知っていた。`cmd` はもともと `adapter` に依存している。

## 判断

- `adapter` の部品は `cmd/daemon.go` で作り、`app.RunWorker` に `app.Adapters`、`app.Watch` に `app.NewMessenger` として渡す。
- 設定やトークンを読んでから作る部品は、作り方の関数で渡す。
- 起動・復旧・終了の順番、二重起動の防止、入れ替えは `internal/app` に残す。
- Discord の Bot が使う `Inbox` と `OwnerActions` は、`assistant` に宣言する。`internal/app` の `Gateway` と `adapter/discord` の両方から同じ型を使うため。
- `internal/app` のテストは、`claude` の代わりのスクリプトを起動せず、`Runner` と `Machine` のモックを使う。

## 結果

- `internal/app` とその下は、`adapter` に依存しない。依存すると go-arch-lint が止める。
- `Adapters` の項目の入れ忘れは、コンパイルでは分からない。`cmd` のテストで確かめる。
- 起動から `claude` のコマンドの実行までを通しで確かめるテストは無くなる。コマンドの起動と出力の読み取りは、`adapter/claude` のテストが確かめる。
