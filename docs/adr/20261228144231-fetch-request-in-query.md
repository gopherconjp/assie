# 発言を読む問い合わせの送り方は query に置く

状態: 採用

## 状況

`assie fetch` と、チャンネルの会話で使う `fetch` の道具は、常駐プロセスの unix socket に頼んで Discord の発言を読む（[20261222210622](20261222210622-token-stays-in-daemon.md)）。

送る側の `Fetch` は、受ける側と一緒に `discord` にあった。そのため、Discord に触れない `cmd` と `turntools` が `discord` に依存していた。

常駐プロセスへのほかの問い合わせは、名前・引数・送り方を `query` に置いている（[20261226110700](20261226110700-group-internal-by-role.md)）。

## 判断

- 送る内容の型 `FetchRequest`、件数の既定値、送る関数 `Fetch` を `query` に置く。
- 受ける側の `ServeFetch` と、読めるチャンネルかどうかの判断は `discord` に残す。
- socket は `fetch.sock` のまま分けておく。送る JSON も変えない。

## 結果

- `cmd` と `turntools` は `discord` に依存しない。`discord` を使うのは、部品を組み立てる `app` だけになる。
