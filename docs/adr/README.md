# ADR（設計判断の記録）

コードにはコメントを書かない（`mise run lint` が検査する）。なぜそう作ったかは、ここに1判断1ファイルで残す。

| 番号 | 判断 |
| --- | --- |
| [0001](0001-no-code-comments.md) | コードにコメントを書かず、判断は ADR に残す |
| [0002](0002-isolate-external-text.md) | 外部の発言は道具を持たない読み手と内省役だけが読む |
| [0003](0003-permission-prompt-via-dm.md) | 許可していない道具は、MCP と unix socket 経由で DM のボタンで尋ねる |
| [0004](0004-token-stays-in-daemon.md) | bot トークンは常駐プロセスだけが持つ |
| [0005](0005-show-what-runs.md) | オーナーに見せた内容と、実行・許可される内容を揃える |
| [0006](0006-single-work-queue.md) | 本体は1本の作業列で、1つずつ最後まで動かす |
| [0007](0007-ordered-ingest-and-cursors.md) | 発言は届いた順に1つずつ取り込み、チャンネルごとのカーソルで重複と取りこぼしを防ぐ |
| [0008](0008-reflect-cadence-and-failures.md) | 消化の間合いと失敗の扱い |
| [0009](0009-board-lifecycle.md) | ボード項目の寿命と DM との同期 |
| [0010](0010-routines.md) | ルーティンの定義と時刻の判定 |
| [0011](0011-claude-cli-invocation.md) | claude CLI の呼び方 |
| [0012](0012-discord-io.md) | Discord とのやりとりの細部 |
| [0013](0013-package-dependencies.md) | パッケージの依存の向きを go-arch-lint で固定する |
| [0014](0014-reader-context-and-recall.md) | 読み手に直前の発言を渡し、拾う側に寄せる |
| [0015](0015-llm-eval.md) | 読み手と内省役の評価を、ケースのファイルと採点役で回す |

書き方: 状況・判断・結果の3節。判断を変えたら、元の ADR の状態を「置き換え: NNNN」にして新しい番号で書く。
