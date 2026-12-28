# 起動と終了の手順を cmd の下に、コマンドごとに置く

状態: 採用

## 状況

[20261228200814](outdated/20261228200814-app-daemon-package.md) で、常駐プロセスの起動・入れ替え・終了と見張りを `internal/app/daemon` に置いた。中には `daemon`・`worker`・`watch` の 3 つのコマンドの手順が同居し、`worker` のフラグの定義も混ざっていた。どれもコマンドの入口で、`internal/app` に残すと、assie 自身のロジックとの境目が分かりにくい。

`internal/app` をやめて、`features` と `core` に分ける案、分類なしで平らに並べる案も考えた。依存の向きは変わらず、前者は分類の名前が増え、後者は直下に 20 個ほど並ぶ。

## 判断

- `internal/app/daemon` を、`cmd/daemon`・`cmd/worker`・`cmd/watch` に分ける。どれも `Run` から始まる。
- `cmd` の直下には、コマンドの定義と、`adapter` の部品とログの出し先を作る処理を置く。`worker` のフラグだけは、`daemon` が同じ名前で渡すので、`cmd/worker` に置く。
- 環境変数からトークンを取り出す処理は、`worker` と `watch` の両方が使うので、`internal/app/config` に置く。
- `internal` は `app`・`adapter`・`pkg` のまま変えない。
- `daemon` と `worker` のテストが使うモックと環境づくりは、`cmd/cmdtest` に置く。名前が `test` で終わる部品は、依存の図に描かず、mutation testing もしない。

## 結果

- `internal/app` に残るのは、assie 自身のロジックだけになる。
- `cmd/名前` は、Go では実行ファイル 1 つを指すことが多い。assie の実行ファイルは `main.go` の 1 つだけで、`cmd` の下はサブコマンドを指す。
