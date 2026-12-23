# mutation testing の結果を、変わった行に絞って PR にコメントする

状態: 採用

## 状況

テストが通っても、そのテストがコードの間違いに気づけるかは分からない。sivchari/gomu でコードをわざと書き換え、テストが落ちるかを確かめたい。入れた時点で全体のスコアは 4 割に届かず、見逃しは 2000 件を超える。gomu が付ける PR コメントはファイルごとの集計だけで、どこを直せばよいかが載らない。

## 判断

- PR で変わったファイルだけを gomu にかけ、集計も指摘も変わった行に絞る。元からある見逃しは出さない。
- コメントは `gomu survivors --format json` をもとに `tools/mutation-comment.jq` で組み立てる。行へのリンク、書き換えの内容、足りないテストを載せる。コメントは marocchino/sticky-pull-request-comment で付け、push のたびに同じコメントを書き換える。
- スコアで CI を落とさない。文言の書き換えなど、テストを足すまでもない見逃しも混ざるため。
- `survivors` はまだリリースに入っていないので、gomu は main のコミットを指す版を `go.mod` の `tool` で固定し、`go tool gomu` で動かす。入ったリリースが出たらそれに上げる。
- `tools/` は `.gomuignore` で外す。
- 変異したコードは、テストが止めているはずの処理まで動かす。引数の検査が外れると daemon が起動するので、`HOME`・`XDG_CONFIG_HOME`・状態の置き場所を一時ディレクトリにして動かし、手元の設定・トークン・socket に触れさせない。`cmd/assie` のテストも `TestMain` で同じように隔離する。

## 結果

- fork からの PR では GITHUB_TOKEN に書き込みの権限がないので、コメントは付けず、workflow の Summary にだけ出す。
- 手元でも `mise run mutation` で同じ内容を見られる。
