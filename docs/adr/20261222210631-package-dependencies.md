# パッケージの依存の向きを go-arch-lint で固定する

状態: 採用

## 状況

パッケージの役目は決まっているが、依存の向きを守る仕組みがなかった。外部の発言を扱う層とモデルを呼ぶ層が混ざると、隔離（[20261222210620](20261222210620-isolate-external-text.md)）や秘密の扱い（[20261222210622](20261222210622-token-stays-in-daemon.md)）を追いにくくなる。

## 判断

- `.go-arch-lint.yml` に依存の向きを書き、`mise run lint` で `go-arch-lint check` を動かす。
- 許す依存は次のとおり。標準ライブラリはどこからでも使える。
  - ルートの `main.go` → cmd
  - `cmd` → app・assistant・config・discord・permission・query・socket（テストで常駐プロセスの代わりに受ける）・store・turntools、外部は cobra だけ
  - `app` → assistant・claude・config・discord・handover・health・permission・query・socket・store・talk
  - `assistant` → claude・clip・config・handover（入れ替えの依頼と進み具合を親とやり取りする）・health（見張りに渡す状態の型を使う）・mcp・permission・prompt・query・question・schedule・sharedfile・socket・store・talk
  - `query` → config・store（引数にルーティンと選択肢の型を使う）・socket
  - `question` → config・prompt・store・talk（質問を出した場所を、保存した項目と相互に直す）
  - `sharedfile` → clip（知見メモに足す文を 1 行にまとめる）
  - `config` → schedule（読み込んだルーティンの時刻の指定を、判定に使う型に直す）、外部は yaml.v3 だけ
  - `claude` → clip（文字数で切る処理を、assistant・discord と共有する）
  - `permission` → mcp・socket（常駐プロセスの unix socket の開き方と呼び方を、fetch・assistant への問い合わせと共有する）
  - `prompt` → clip・store（発言と項目を、モデルに渡す文に直す）
  - `turntools` → assistant（MCP サーバーと道具の名前）・config・discord・mcp・query・socket（テストで常駐プロセスの代わりに受ける）・store（道具が `discord.Fetch` を使う。`discord` は assistant に依存するので、assistant に置くと循環する）
  - `discord` → assistant・clip・config・permission・prompt・query（どの作業からの呼び出しかを伝える環境変数の名前）・question（質問を出す場所を決める）・socket・store・talk、外部は discordgo だけ
  - `handover`・`health`・`store`・`talk` と、`internal/pkg` の `clip`・`mcp`・`mcptest`・`schedule`・`socket` → 内部のパッケージに依存しない
  - `tools/lint` の `main` → `tools/lint` のリンター、外部は golangci-lint だけ（[20261226051211](20261226051211-golangci-lint-main.md)）
  - `tools/lint` のリンター → `tools/lint` のリンターの中だけ（共通処理を使う）、外部は go/analysis と golangci-lint の plugin-module-register だけ
  - `tools/eval` → assistant・claude・config・prompt・store・talk（評価する対象）、外部は yaml.v3 だけ
  - `permission` と `turntools` のテスト → `mcptest`（MCP サーバーにクライアントとしてつなぐ）
  - 公式の MCP Go SDK を使えるのは、`permission`・`turntools`・`mcp`・`mcptest` だけ（[20261226134615](20261226134615-official-mcp-sdk.md)）
- パッケージの置き場所は、役割で分ける（[20261226110700](20261226110700-group-internal-by-role.md)）。
- Discord（discordgo）を知るのは discord だけ。assistant は `Chat` インターフェース越しに Discord を使い、テストでは mimic のモックに差し替える。
- インターフェース越しの注入（`permission.Serve` に Bot を渡すなど）は依存とみなさないので、deepScan は切る。

## 結果

- 新しいパッケージや依存を足すときは `.go-arch-lint.yml` も直す。
