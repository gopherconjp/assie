# 0001 コードにコメントを書かず、判断は ADR に残す

状態: 採用

## 状況

コードのコメントに「なぜそうしたか」「外すと何が壊れるか」を書いていた。コメントはコードと一緒に直されないまま古くなりやすく、判断の経緯がファイルに散らばって見渡せなかった。

## 判断

- Go のコードにコメントを書かない。例外は `//go:` で始まる指示（`//go:embed` など）と `//nolint` だけ。
- 何をするかは名前とテストで表す。なぜそうしたかは `docs/adr/` に1判断1ファイルで書く。
- golangci-lint の module plugin `nocomment`（`tools/nocomment`、別モジュール）がコメントを見つける。`mise run lint` が `.custom-gcl.yml` から `bin/golangci-lint-custom` をビルドして動かす。

## 結果

- 公開している識別子にも doc comment が付かない。golangci-lint は `exclusions.presets: [comments]` で、doc comment を求める指摘（revive の `exported` など）を外している。
- 判断を変えるときは ADR も直す。古い判断を消さず、置き換えたことを記す。
