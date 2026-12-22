# 許可していない道具は、MCP と unix socket 経由で DM のボタンで尋ねる

状態: 採用

## 状況

本体は `claude -p` で動くので、端末で許可を尋ねられない。`allowed_tools` にない道具を黙って断ると、できる仕事が狭くなる。

## 判断

- 本体を `--permission-prompt-tool mcp__discordagent__approve` で起動する。claude は許可されていない道具を使う前にこの MCP の道具を呼ぶ。
- その MCP サーバーは `discord-agent permission-mcp` として claude の子プロセスで動き、道具は `approve` の1つだけ。常駐プロセスが `state_dir/permission.sock` で開いている unix socket に問い合わせる。
- 常駐プロセスは DM に「許可／断る」のボタンを出し、オーナーの答えを返す。ボタンを押せるのは `owner_id` だけ。
- socket は `0600`、`state_dir` は `0700` で作る。
- 問い合わせ1件ごとに接続を1本使う。claude 側が切れたら（時間切れなど）尋ねるのをやめる。返事は1行だけなので、相手からの読み込みが戻るのは切れたときだけ、という性質で切断を検知する。
- 答えがないまま本体の時間切れになったら、断ったことにする。
- `ask_permission: false` なら尋ねずに断る。

## 結果

- 許可すると、claude が渡した入力をそのまま `updatedInput` として返す。オーナーが見る内容と許可する内容を揃える必要がある（[20261222210623](20261222210623-show-what-runs.md)）。
