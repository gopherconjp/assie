# claude CLI の呼び方

状態: 採用

## 状況

モデルは Claude Code の `claude -p` で呼ぶ。子プロセスなので、止まる・出力をつかんだまま残る、といったことが起きる。

## 判断

- `--output-format json` で呼び、結果・構造化出力・session ID・使った context を読む。オーナーとの DM の会話だけは stream-json で呼ぶ（[20261223223454](20261223223454-hand-dms-to-running-claude.md)）。
- プロンプトは引数でなく stdin で渡す。引数の長さの上限と、`ps` への露出を避ける。
- `exec.Cmd.WaitDelay` を 10 秒にする。殺したあと、孫プロセスが出力をつかんだままでも待ち続けない。外すと時間切れが効かず、本体や消化が止まる。材料コマンドも同じ。
- 本体は既定の system prompt を残し、`--append-system-prompt` で環境の説明と行動原則を足す。行動原則は `state_dir/principles.md` があればそれを、なければ同梱のものを使う。
- 本体の会話は session ID で続ける（`--resume`）。会話は DM とチャンネルごとに持つ。読み手と内省役は会話を残さない（`--no-session-persistence`）。
- context の使用量は、最後の API 呼び出しの入力トークン（キャッシュを含む）を、いちばん大きい context window で割って求める。
- テストでは `claude.Runner` を mimic のモックに差し替える。本物の claude を使う E2E は `ASSIE_E2E=1`、読み手と内省役の評価は `mise run eval` で別に動かす（[20261222233053](20261222233053-llm-eval.md)）。

## 結果

- claude CLI の出力形式が変わると読めなくなる。E2E で確かめる。
