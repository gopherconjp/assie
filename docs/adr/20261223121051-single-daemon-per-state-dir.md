# 同じ state_dir の daemon は、ファイルロックで1つに限る

状態: 採用

## 状況

`assie daemon` は socket を開く前に、同じパスの socket を消す。異常終了した daemon の socket が残っていても起動できるようにするためだが、動いている daemon の socket も消していた。2つ目を起動すると1つ目の接続口が奪われ、2つ目が終わると、1つ目は動いているのに `assie fetch` などがつながらない。同じトークンで Discord に二重につながり、`state.json` も互いに上書きする。

## 判断

- 常駐は親と子に分けたので、親が `supervisor.lock`、子が `daemon.lock` を取る（[20261223224601](20261223224601-swap-daemon-under-parent.md)）。以下は子の話で、トークンの取り出しと `state.json` を読めるかの確認は、ロックの前に済ませる。入れ替えのときは、Discord への接続もロックの前にし、届いたものは処理せずに溜める。
- daemon は設定を読んだ直後に `state_dir/daemon.lock` を `flock` で排他ロックする。取れなければ、すでに動いていることと `state_dir` を伝えるエラーで終わる。トークンの取り出し、`state.json` の読み込み、Discord への接続、socket の作成はすべてロックの後に行う。
- 親のロックは待たずに諦める。launchd の `kickstart -k` は前のプロセスが終わってから次を起動するので、待つ必要がない。
- ロックは自分では外さず、プロセスの終了で OS に外させる。異常終了でも残らない。終了処理の途中で外すと、古い daemon が socket を片付ける前に次の daemon が socket を開き、それを消されるおそれがある。
- ロックファイルは消さない。消すと、古いファイルと新しいファイルを別々のプロセスがロックできてしまう。ファイルが残っていても、ロックはかかっていない。
- ロックは `O_CLOEXEC` で開き、子プロセス（claude）に継がせない。daemon が死んだあとに claude が残っても、次の起動を妨げない。
- socket を開く前に既存のものを消す処理は残す。ロックを持っていれば、残っている socket は前の daemon のものだと言える。
- PID ファイルは使わない。異常終了で残り、PID が使い回されると誤判定する。
- 二重起動と再起動は、テストのバイナリを daemon として起動し、偽の Discord につないで確かめる。discordgo の接続先を差し替え、`internal/cli` のコマンドから起動するので、`internal/daemon/daemon_test.go` だけは依存の検査（[20261222210631](20261222210631-package-dependencies.md)）から外す。

## 結果

- launchd で常駐させたまま手で `assie daemon` を打つと、手で打ったほうがエラーで終わる。逆に手で動かしている間は、launchd が起動し直すたびにエラーで終わり、手で動かしたほうを止めると launchd の側が動き出す。
- 防げるのは同じ `state_dir` の二重起動だけ。`state_dir` を分けて同じトークンを使うと、Discord には二重につながる。
