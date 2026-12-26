# AI エージェント向けの手引き

開発の決まりは [CONTRIBUTING.md](CONTRIBUTING.md) に従う。

## ADR

main に入った ADR の本文は書き換えない。判断を変えるときや、新しい判断をしたときは、新しい ADR を書き、元の ADR へリンクする。数行の補足や名前の変更だけなら、ADR は作らない。変えてよいのは、判断を置き換えたときの状態の行と、リンク先のパスだけ。

判断が今のコードと合わなくなった ADR は、`docs/adr/outdated/` に移し、その ADR との間のリンクをつなぎ直す。

## push する前に

push のたびに、最新の main とコンフリクトしないかを確かめる。

1. 変更をコミットしてから `git fetch origin main && git merge-tree --write-tree --name-only origin/main HEAD` を実行する。作業ツリーは変わらない。終了コードが 0 ならコンフリクトなし、1 ならコンフリクトありで、該当するファイル名が出る。
2. コンフリクトがあれば `git merge origin/main` で取り込み、両方の変更の意図を残して直す。どちらを残すか決められないときは、ユーザーに確かめる。
3. 直したらコミットし、1 からやり直す。コンフリクトなしになったら push する。lint とテストはフックが動かす（[CONTRIBUTING.md](CONTRIBUTING.md#準備) の設定を済ませておく）。

## PR の本文

PR を作るときと、PR のあるブランチに push したあとは、[`write-pr-body` スキル](.claude/skills/write-pr-body/SKILL.md)を使う。作る前のレビューの手順も、このスキルに書いてある。

## push したあとに

main は push のあとにも進むため、PR が開いている間は 1 時間ごとにコンフリクトを確かめる。

1. PR を作ったら、定期実行の手段（予約タスクや `/loop` など）で次の確認を予約する。手段がない環境では、監視できないことをユーザーに伝える。
2. 確認のたびに PR の状態を見る。マージ済みか閉じられていれば、予約を消して終える。
3. 開いていれば `git fetch origin main <PR のブランチ> && git merge-tree --write-tree --name-only origin/main origin/<PR のブランチ>` で確かめる。コンフリクトがなければ、次の確認を待つ。
4. コンフリクトがあれば、PR のブランチに切り替えて `git pull --ff-only origin <PR のブランチ>` で最新にし、「push する前に」の 2 以降で直して push する。直した内容をユーザーに伝え、元のブランチに戻る。別の作業の未コミットの変更があるときは、直すのを次の確認に回す。
