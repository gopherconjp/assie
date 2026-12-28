# 常駐プロセスの動かし方を internal/app/daemon に置く

状態: 置き換え: [20261228202752](../20261228202752-entry-packages-in-cmd.md)

## 状況

[20261226110700](../20261226110700-group-internal-by-role.md) で、`daemon` を `app` に改名し、`internal/app` の直下に置いた。部品を束ねる assie そのもの、と考えたため。`adapter` の部品を作る処理は `cmd` に移した（[20261228194521](../20261228194521-wire-adapters-in-cmd.md)）ので、直下に残ったのは、常駐プロセスの起動・入れ替え・終了と見張りだけになった。`app` という名前からは、その中身が分からない。

## 判断

- 直下のファイルを `internal/app/daemon` に移し、パッケージ名を `daemon` に戻す。部品を束ねる役割は `cmd` に移り、`assie daemon` で動く常駐プロセスを受け持つパッケージになったため。
- `Adapters` は `WorkerAdapters` に改名する。`adapter` を 4 つとも使うのは `worker` だけで、ほかのコマンドは自分に要るものだけを使うため。
- `internal/app` の直下には Go のファイルを置かず、中のパッケージに分ける。

`cmd` にまとめる案は採らない。コマンドの定義に、起動や終了の手順が混ざるため。

## 結果

- `.go-arch-lint.yml` と依存の図の `app.app` は、`app.daemon` になる。
- 動きは変わらない。
