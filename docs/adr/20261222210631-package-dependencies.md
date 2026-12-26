# パッケージの依存の向きを go-arch-lint で固定する

状態: 採用

## 状況

パッケージの役目は決まっているが、依存の向きを守る仕組みがなかった。外部の発言を扱う層とモデルを呼ぶ層が混ざると、隔離（[20261222210620](20261222210620-isolate-external-text.md)）や秘密の扱い（[20261222210622](20261222210622-token-stays-in-daemon.md)）を追いにくくなる。

## 判断

- `.go-arch-lint.yml` に依存の向きを書き、`mise run lint` で `go-arch-lint check` を動かす。
- 許す依存は次のとおり。標準ライブラリはどこからでも使える。
  - ルートの `main.go` → cmd
  - `cmd` → agent・config・daemon・discordbot・permission・socket（テストで常駐プロセスの代わりに受ける）・store・turnmcp、外部は cobra だけ
  - `daemon` → agent・claude・config・discordbot・permission・socket・store・supervisor・watch
  - `turnmcp` → agent・config・discordbot・mcp・socket（テストで常駐プロセスの代わりに受ける）・store（道具が `discordbot.Fetch` を使う。`discordbot` は agent に依存するので、agent に置くと循環する）
  - `discordbot` → agent・clip・config・permission・prompt・socket・store、外部は discordgo だけ
  - `agent` → claude・clip・config・permission・prompt・schedule・sharedfile・socket・store・supervisor（入れ替えの依頼と進み具合を親とやり取りする）・watch（見張りに渡す状態の型を使う）
  - `claude` → clip（文字数で切る処理を、agent・discordbot と共有する）
  - `config` → schedule（読み込んだルーティンの時刻の指定を、判定に使う型に直す）、外部は yaml.v3 だけ
  - `permission` → socket（常駐プロセスの unix socket の開き方と呼び方を、fetch・agent への問い合わせと共有する）
  - `prompt` → clip・store（発言と項目を、モデルに渡す文に直す）
  - `sharedfile` → clip（知見メモに足す文を 1 行にまとめる）
  - `clip`・`schedule`・`socket`・`store`・`supervisor`・`watch` → 内部のパッケージに依存しない
  - `tools/lint` → `tools/lint` の中だけ、外部は go/analysis と golangci-lint の plugin-module-register だけ
  - `tools/eval` → agent・claude・config・prompt・store（評価する対象）、外部は yaml.v3 だけ
- `tools` に依存してよいのは `tools/lint` の中どうしだけにし、`main.go`・`cmd`・`internal` からは使わない。リンターの共通処理は `tools/lint` に閉じる。
- Discord（discordgo）を知るのは discordbot だけ。agent は `Chat` インターフェース越しに Discord を使い、テストでは mimic のモックに差し替える。
- インターフェース越しの注入（`permission.Serve` に Bot を渡すなど）は依存とみなさないので、deepScan は切る。

## 結果

- 新しいパッケージや依存を足すときは `.go-arch-lint.yml` も直す。
