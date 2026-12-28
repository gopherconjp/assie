# internal を app・adapter・pkg に分け、役割の分かる名前にする

状態: 採用（`app` の直下のファイルと、`daemon` → `app` の改名は [20261228200814](outdated/20261228200814-app-daemon-package.md) で変えた）

## 状況

`internal` に 15 個のパッケージが横並びで、開いても何がどこにあるか分からなかった。中心の `agent` と 25 行の `clip` が同じ重みに見えた。`daemon`・`supervisor` のような仕組みの名前は、assie の何を受け持つのかを表していなかった。

`agent` は assie 全体を指していたが、`runAgent` や `prompt.AgentSystem` では、作業を任されて動く Claude を指していた。

説明の文書を足さず、ディレクトリと名前だけで役割が伝わるようにしたい。

## 判断

- `internal` の直下は「何を知っているか」で 3 つに分ける。
  - `app`: assie 自身のこと。直下のファイルは、部品を組み立てて起動する。
  - `adapter`: 外の相手とのつなぎ。assie のことも外の相手も知っていてよい。
  - `pkg`: どちらも知らない共通の部品。別のツールにそのまま写しても使えるものだけを置く。
- 1 つのパッケージのためにあるものは、その下に置く（`assistant` の `query`・`question`・`sharedfile`・`talk`、`claude` の `permission`・`prompt`・`turntools`）。
- `app` の下は扱うものの名詞で、`adapter` の下は相手の名前で、`pkg` の下は仕組みの名前で呼ぶ。
- 名前を次のように変える。
  - `agent` → `assistant`（型も `Assistant`）。`agent` は、作業を任されて動く Claude だけを指す言葉にする。
  - `daemon` → `app`。部品の 1 つではなく、部品を束ねる assie そのものなので。
  - `supervisor` → `handover`。落ちた子を起こし続けるのではなく、古い版から新しい版へ引き継ぐので。型は `Supervisor` を `Runner`、`Deploy` を `Status` にする。
  - `watch` → `health`。扱うのは assie の健康状態と、止まったときの復旧なので。
  - `discordbot` → `discord`、`turnmcp` → `turntools`。
- コマンドの名前（`assie daemon`・`assie deploy`・`assie watch`）、親と子のやり取りの JSON、`state_dir` のファイルの名前は変えない。古い版や使う人との約束なので。
- 共通の部品も `internal` の外には出さない。外から使う予定がなく、出すと互換性を保つ必要が生まれる。

## 結果

- `assistant` はまだ大きい。質問の保存・期限・メッセージの後始末は `assistant/question` に、どこで、だれと話しているかは `assistant/talk` に、常駐プロセスへの問い合わせの名前・引数・送り方は `assistant/query` に分けた。会話・ボード・ルーティンの切り出しは、別の変更で 1 つずつ進める。`Assistant` の状態を使う処理は、`assistant` に残す。
- `discord` は `assistant` の `Chat` に合わせるが、`claude` の `Runner` は `claude` にあり、`assistant` が `claude` に依存する。向きを揃えるのは別の変更にする。
