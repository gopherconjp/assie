# assie

**Discord を見張り、あなたがやること・決めることだけを DM のボードに集める常駐エージェント**（Go）。

| 人間がやること | エージェントがやること |
| --- | --- |
| DM に届く項目をボタンで答える（する／しない／既読／不要） | Discord を見張る・Issue と見比べる・承認された作業を実行する |
| DM で頼む・チャンネルで bot をメンションして頼む | 調べる・書く・直す・定期の見回り |
| 道具の許可を DM のボタンで答える | 許されていない道具を使う前に尋ねる |
| 質問にボタンで答える | 決めてほしいことを、選択肢を付けて尋ねる |

## 名前の由来

assie は「アッシー」と読みます。GopherCon Japan の運営を手伝うアシスタント（assistant）の愛称で、綴りはネッシー（Nessie）にならいました。

## しくみ

```mermaid
flowchart LR
  D[Discord の<br/>チャンネル・スレッド] -->|gateway| I[(未処理の通知<br/>state.json)]
  I --> R[読み手 haiku<br/>道具なし]
  R -->|要旨と案だけ| F[内省役 sonnet<br/>道具なし]
  C[材料コマンド<br/>gh project item-list] --> F
  F --> B[ボード = オーナーへの DM<br/>ボタン付き]
  B -->|する| A[本体 opus<br/>claude -p・workdir]
  H((オーナー)) -->|DM・メンション| A
  M((ほかの人)) -->|メンション<br/>読み取りと返信だけ| A
  A -->|結果| B
```

- 発言の本文を読むのは**読み手だけ**。道具・MCP・設定を持たない `claude -p` で動く。
- 内省役が受け取るのは読み手の要旨だけで、こちらも道具を持たない。ボードへの反映はプログラムが行う。
- 外へ手を動かすのは、オーナーが「する」を押した項目と、オーナーの依頼（DM・メンション）・ルーティンだけ。ほかの人のメンションにも本体が返事をするが、使えるのは発言の読み取りと検索だけにする。選んだ運営メンバーの依頼は、危険なものを除いて、オーナーの依頼と同じ道具と許可で動かす。`allowed_tools` にない道具は、使う前に DM で許可を尋ねる。
- 本体は `assie fetch` で Discord の発言を読める（読み取りだけ）。fetch は常駐プロセスに socket で頼んで読み、bot トークンは常駐プロセスだけが持つ。承認された項目は、実行の前に根拠のスレッドを読み直し、済んでいないかを確かめる。
- 「しない」の理由・「不要」は `notes.md`（知見メモ）に残り、次から読み手と内省役の判断材料になる。本体も、DM の会話やルーティンの中で `assie notes edit` を使ってこのメモを書き直せる。
- 発言は 15 秒静かになったら（続いていても 5 分たったら）まとめて消化する。止まっていた間の発言は、起動時にチャンネルごとのカーソルから取り込む。
- 消化に失敗したら、発言のせいか障害のせいかを Bot が見分ける。障害なら発言を残して直るのを待ち、発言のせいで失敗が続き、ほかの発言は通るものだけを飛ばして、リンクを DM で知らせる。障害が 30 分以上続いたら、止まっていることを DM で一度だけ知らせ、直ったらそれも知らせる。

## 入れ方

必要なもの: Claude Code（`claude` が PATH にあり、ログイン済み）、`gh`（ログイン済み。材料コマンドと本体が使う）、入れるための Go 1.27 以上か mise。

### 1. Discord の bot を用意する

1. [Developer Portal](https://discord.com/developers/applications) でアプリを作り、Bot のトークンを控える。
2. **Bot → Privileged Gateway Intents → Message Content Intent を ON**（OFF だと本文が空で届く）。
3. OAuth2 → URL Generator で scope `bot` を選び、サーバーに招待する。権限は `View Channels`・`Read Message History`・`Send Messages`・`Send Messages in Threads`・`Embed Links`・`Attach Files`・`Add Reactions`。チャンネルに書くのは、メンションした人への返信と、その依頼についての質問と許可の確認だけ。
4. 読ませたいチャンネル（非公開チャンネル含む）で、bot のロールに閲覧権限を付ける。
5. オーナーが bot と同じサーバーにいて、サーバーのメンバーからの DM を受け取れる設定にする。

### 2. 入れる

どちらかで入れます。

```sh
# go install（~/go/bin に入る）
go install github.com/gopherconjp/assie@latest

# mise（Release のバイナリを入れる）
mise use -g github:gopherconjp/assie
```

### 3. 設定して動かす

```sh
mkdir -p ~/.config/assie
cp config.example.yaml ~/.config/assie/config.yaml   # guild_id・owner_id・workdir を埋める
printf 'DISCORD_TOKEN=%s\n' '<bot のトークン>' > ~/.config/assie/env && chmod 600 ~/.config/assie/env   # 本体はこのディレクトリを読めない
assie daemon   # 設定ファイルと同じディレクトリの env も読む
```

常駐させるなら [docs/launchd.plist.example](docs/launchd.plist.example) を使います。mise で入れたときは、plist の起動パスを `~/.local/share/mise/installs/github-gopherconjp-assie/latest/assie` にします。shim を起動すると、本体が打つコマンドのパスに版が入り、`allowed_tools` の許可が更新のたびに外れます。

### 4. 更新する

更新はブルーグリーンデプロイです。新しい版を今の版と並べて準備し、作業が空いたら切り替え、失敗したら前の版に戻します。

実行ファイルを入れ直してから、`assie deploy` を打ちます。`assie deploy` は入れ直した実行ファイルを使い、ダウンロードやビルドはしません。`config.yaml` と `env` を直したときも `assie deploy` を打ちます。

```sh
go install github.com/gopherconjp/assie@latest   # または mise up github:gopherconjp/assie
assie deploy
assie status   # deploy に進み具合、version と started_at に今動いている版が出る
```

`assie deploy` はすぐ終わります。新しい版の準備ができ、動いている作業と待っている依頼がなくなったら切り替わります。待つ時間に上限はなく、その間も今の版が依頼を受けます。

- 新しい版が準備や起動に失敗したら、今の版を使い続けます。理由は `assie status` の `deploy` に出ます。
- 切り替えには数秒かかります。その間の DM は、新しい版が拾います。その間のボタンとチャンネルでの依頼も新しい版が拾いますが、ボタンに「失敗しました」と出たら押し直してください。`!model`・`!mode` の選択肢は出し直し、運営メンバーを変える提案はもう一度頼んでください。
- `state_dir` を変えたときと、`assie deploy` のない版から上げるときは、次の再起動が要ります。入れ替えを受け持つ親プロセスは `assie deploy` では新しくならないので、親を直した版にするときも再起動します。
- 親の版は `assie status` の `supervisor_version` に出ます。`version` と違うか空（版を伝えない古い親）なら、親は古い版のままです。親を直した版でなければ、違っていても再起動は要りません。
- 再起動は、`assie status` から `deploy` が消えてから、作業のないときにします。入れ替えに失敗したまま再起動すると、入れ直した版で起動し、前の版には戻れません。

```sh
launchctl bootout gui/$(id -u)/jp.gophercon.assie
while launchctl print gui/$(id -u)/jp.gophercon.assie >/dev/null 2>&1; do sleep 1; done   # 止まりきるのを待つ
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/jp.gophercon.assie.plist
```

`launchctl kickstart -k` は使いません。実行ファイルを入れ直したあとに打つと、macOS が署名の不一致で起動を拒否し、前の版に戻しても起動しないことがあります。返事が来なくなり、`launchctl print gui/$(id -u)/jp.gophercon.assie` に `last exit code = 78: EX_CONFIG` と出たら、上の手順で登録し直してください。

作業中の再起動・停止は、動いている作業の終わりを待つので、最長で約 1 分かかります（plist の `ExitTimeOut`。macOS の上限は 60 秒で、書かないと数秒）。

- それより長い作業は途中で切れます。承認して実行していた項目は、次の起動で失敗になり「もう一度」が出ます。DM・チャンネルの依頼とルーティンは、知らせもやり直しもありません。
- 止まるのを待つ間に送った依頼は、👀 が付いても実行されません。起動し直してから送ります。
- 止まっている間に届いた DM は、次に起動したときに拾います（新しい側から 100 件まで）。

## コマンド

常駐も、常駐プロセスに尋ねる道具も `assie` のサブコマンドです。一覧は `assie --help`、コマンドごとの説明は `assie <コマンド> --help` で見られます。

人が使うもの:

| コマンド | 中身 |
| --- | --- |
| `assie daemon` | 常駐して Discord を見張る。`--config` で設定ファイル、`--debug` で詳しいログ |
| `assie watch` | 常駐プロセスを見張り、止まったら 1 回だけ再起動して DM で知らせる。`daemon` とは別に launchd で動かす。`--config` と `--debug` は `daemon` と同じ |
| `assie deploy` | ブルーグリーンデプロイで、動いている作業を切らずに、常駐プロセスを新しい版と設定に入れ替える。入れ直した実行ファイルを使い、ダウンロードやビルドはしない |
| `assie status` | 版・親プロセスの版（`supervisor_version`）・起動時刻と、今効いている `agent_model`・`permission_mode`（DM で切り替えているかどうかも）・`allowed_tools`・`context_commands` の名前・見張る対象。入れ替えの途中か失敗したときは、その状態と理由（`deploy`） |
| `assie version` | この実行ファイルの版。常駐が止まっていても、設定がなくても使える。動いている常駐の版は `assie status` で見る |

#### 止まったときに気づく

`assie watch` は、常駐プロセスを別のプロセスから見張ります（[ADR](docs/adr/20261224210000-watch-daemon.md)）。Mac が起きているのに 5 分続けて応答がなければ、launchd に登録し直す再起動を 1 回だけ試し、結果を DM で知らせます。戻らないと知らせたあとに復旧したら、それも知らせます。

[docs/launchd.watch.plist.example](docs/launchd.watch.plist.example) を `~/Library/LaunchAgents/jp.gophercon.assie.watch.plist` に置いて登録します。

```sh
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/jp.gophercon.assie.watch.plist
```

- 常駐プロセスをわざと止めるときは、先に見張りを止めます。止めないと、5 分後に見張りが起動し直します。
- `assie deploy` のあと、見張りも 1 分ほどで、入れ直した実行ファイルと設定に自分で切り替わります。登録し直すのは、見張りの plist を変えたときだけです。
- 見張りの plist の起動パスは、常駐プロセスの plist と同じにします。違うと、見張りだけ古いバージョンのまま動きます。
- 常駐プロセスの Label や plist の場所を変えているなら、`config.yaml` の `watch` に書きます。

```sh
launchctl bootout gui/$(id -u)/jp.gophercon.assie.watch   # 見張りを止める
launchctl bootout gui/$(id -u)/jp.gophercon.assie         # 常駐プロセスを止める
```

#### 様子を画面で見る

生死・バージョン・件数・動いている作業・最近のエラーを、スマートフォンからも開ける画面で見られます。Cloudflare Workers に置き、見張りが 30 秒ごとに状態を送ります。動いている作業は、種類と、チャンネルの名前・ルーティンの名前・項目の番号を送ります（[ADR](docs/adr/20261228100012-send-running-works.md)）。エラーは、時刻・種類と、本体が `assie errors mark` で付けた状態（未確認・調査中・対応中・解消済み）を送ります（[ADR](docs/adr/20261228104846-error-status.md)）。DM や依頼の本文は送りません。使わないなら、この手順は要りません。

1. [assie-dashboard](https://github.com/rin2yh/assie-dashboard) の README に沿って、画面を自分の Cloudflare に載せ、Access とサービストークンを用意する。
2. トークンを `~/.config/assie/env` に、画面の URL を `config.yaml` の `watch.url` に書き、見張りを登録し直す。

```sh
ASSIE_WATCH_CLIENT_ID=<Client ID>
ASSIE_WATCH_CLIENT_SECRET=<Client Secret>
```

画面が「状態不明」になったら、見張りからの報告が 3 分より長く途切れています。Mac のスリープか電源断、または見張りの停止です。このときは DM では知らせません。サービストークンには期限があるので、切れたときも「状態不明」になります。

本体が使うもの（手元の端末からも打てる。使える場所は中身の欄のとおり）:

| コマンド | 中身 |
| --- | --- |
| `assie board` | ボードの開いている項目 |
| `assie board resend` | 開いている項目と失敗した項目を、ボタン付きのまま DM の一番下に出し直す。番号を渡すとその項目だけ、`--all` なら全部（一度に 10 件まで）。オーナーとの DM の会話中と、ルーティンの実行中だけ使える |
| `assie board close` | 済んだ項目を番号で閉じる。オーナーとの DM の会話中だけ使える |
| `assie ask` | 質問と 2〜5 個の選択肢を、ボタン付きで出す。DM の会話とルーティンではオーナーの DM に、チャンネルの依頼ではその依頼への返信に出る。それ以外では使えない。ルーティンでは、答えのあとにすること（`--then`）も付ける。`--replace <番号>` を付けて尋ねると、新しい質問を出せてから、同じ場所に出した前の質問を取り下げる |
| `assie ask list` | 答えを待っている質問を番号と選択肢付きで出す。同じ場所に出した質問だけ |
| `assie ask withdraw` | 番号を渡した質問を取り下げて消す。同じ場所に出した質問だけ |
| `assie routines` | 登録済みのルーティンの名前・時刻・前回の実行時刻・登録先（`prompt` は出さない） |
| `assie routines file` | `routines.yaml` の版と、番号を付けた項目を `prompt` も含めて出す |
| `assie routines add`・`change`・`remove` | 読んだ版を `--version` に渡して、`routines.yaml` の項目を足す・変える・消す。`change` と `remove` には、番号と今の名前（`--current`）も渡す |
| `assie notes` | 知見メモを版と一緒に出す |
| `assie notes edit` | `--version <版> --old '<今の文>' --new '<新しい文>'` で、知見メモの一部を直す |
| `assie members` | 今の運営メンバーと、どこで決めたか（`config.yaml` か DM のボタンか）。DM で外した人も出す |
| `assie members find` | サーバーにいる人を名前の始まりで探し、user ID を出す |
| `assie members add`・`remove` | 運営メンバーに足す・外す提案を、ボタン付きであなたの DM に出す。ボタンを押すまで変わらない。オーナーとの DM の会話中だけ使える |
| `assie errors` | 最近のエラーの ID・時刻・種類・状態。新しい順に 20 件まで |
| `assie errors mark` | `<状態> <ID>...` で、エラーの状態を `unchecked`（未確認）・`investigating`（調査中）・`fixing`（対応中）・`resolved`（解消済み）のどれかに変える。自動では変わらない |
| `assie fetch` | 常駐プロセスに頼んで Discord の発言を読む |

`notes` と `notes edit`、`routines` の `file`・`add`・`change`・`remove`、`members` と `errors` とその操作は、チャンネルの会話では使えません。`notes edit` と `routines` の書き換えは、読んだあとにファイルが変わっていたら書かずに断るので、読み直してやり直します。

本体はこれらを自分で打って確かめます。`fetch` のほかは、使うたびに DM で許可を尋ねます。確認なしで使わせるなら、`claude.allowed_tools` に足します。パスは常駐を起動している実行ファイルの絶対パスで、本体のプロンプトに出るものと同じにします。

```yaml
    - Bash(/Users/you/go/bin/assie --help)
    - Bash(/Users/you/go/bin/assie routines)
    - Bash(/Users/you/go/bin/assie routines file)
    - Bash(/Users/you/go/bin/assie routines add --help)
    - Bash(/Users/you/go/bin/assie routines change --help)
    - Bash(/Users/you/go/bin/assie routines remove --help)
    - Bash(/Users/you/go/bin/assie notes)
    - Bash(/Users/you/go/bin/assie notes edit *)
    - Bash(/Users/you/go/bin/assie status)
    - Bash(/Users/you/go/bin/assie board)
    - Bash(/Users/you/go/bin/assie board resend *)
    - Bash(/Users/you/go/bin/assie board close *)
    - Bash(/Users/you/go/bin/assie ask *)
    - Bash(/Users/you/go/bin/assie errors)
    - Bash(/Users/you/go/bin/assie errors mark *)
    - Bash(/Users/you/go/bin/assie members)
    - Bash(/Users/you/go/bin/assie members *)   # 足す・外すのは提案だけで、変えるにはボタンが要る
```

ルーティンの質問や、メンバーの依頼からの質問をボタンで出させるなら、`ask` を足します。足さないと、質問を出す許可にあなたが答えるまで本体が止まり、答えないまま `claude.timeout` が来るとそのルーティンは失敗します。ルーティンでボードを知らせるなら、同じ理由で `board resend` も足します。`notes` と `notes edit` も同じです。会話の引き継ぎでも本体が知見メモに書くことがあるので、足さないと、許可にあなたが答えるまで、その会話の次の依頼が待つことがあります。

`assie routines *` を足すと、ルーティンの登録・変更・削除も確認なしになります。書く前に尋ねさせるなら足しません。

## 使い方

| いつ | やること |
| --- | --- |
| 項目が届いたら | 「する」で本体が実行して結果を返信、「しない」で理由（任意）を残す。お知らせは「既読」「不要」 |
| 頼みたいとき | bot に DM する。返信で送ると、返信先（ボードの項目など）も本体に渡る。👀 が付いたら受け取り済みで、終わったら返事が来る |
| 項目を会話で済ませたとき | DM で頼んで済んだ項目は、本体が閉じる。閉じた項目は返事に出る |
| チャンネルで頼みたいとき | bot（か bot と同じ名前の、bot だけのロール）をメンションして書く。そのチャンネルの直近の発言を添えて本体に渡り、返事はそこに返る |
| ほかの人が頼んだら | チャンネルで bot をメンションした人には、あなたのボタンを待たずに返事が返る（下の「ほかの人の依頼」）。止めるなら `discord.guests.answer: false` にして再起動する |
| 運営メンバーの依頼を、自分の依頼と同じように進めさせたいとき | DM で「○○さんを運営メンバーに足して」と頼み、届いた提案の「足す」を押す。外すときも同じ（下の「メンバーの依頼」） |
| 許可を聞かれたら | 「許可」か「断る」。答えないまま本体の時間切れになると断ったことになる |
| 選択肢で聞かれたら | ボタンで選ぶ。選択肢にない答えは、その質問に返信して書く（返信すると質問は閉じる）。答えると本体が、尋ねた会話（ルーティンなら DM の会話）で続きを進める。チャンネルで頼んだ作業からの質問は、そのチャンネルに出る。ルーティンからの質問には、答えのあとにすることも出る。何時間たってからでも、常駐を再起動したあとでも押せる。答えが本体に渡ると、質問のメッセージは消える。質問に返信せず文章で答えたときや、質問が要らなくなったときは、本体が取り下げて消す |
| 項目のボタンが流れたら | `!board` と送るか、本体に頼む。開いている項目が、ボタン付きのまま DM の一番下に出し直される。古いメッセージは消え、閉じるまでの期間は変わらない。一度に 10 件までで、残りは一覧で出る。もう一度送ると続きから出る |
| 本体のモデルを変えたいとき | DM で `!model` と送り、セレクトで選ぶ。claude が挙げたモデルが並び、選んだものを1回動かしてから切り替える。動かなければ元のまま、理由が出る。`config.yaml` の `agent_model` を直したときは、再起動するまで起動時の値を使う |
| 本体の権限モードを変えたいとき | DM で `!mode` と送り、セレクトで選ぶ。確認をすべてなくすモードは出ない。`auto` にすると、ルーティンの登録も含めて、許可を尋ねることはほとんどなくなる（代わりに claude の分類器が確かめる） |
| コマンド | DM で「メニュー」か「ヘルプ」（`menu`・`help`・`!menu` も同じ）とだけ送ると、ボタンで出る。手で打つなら `!board`（開いている項目を出し直す）・`!model`・`!mode`。`!board` は、チャンネルで送っても DM に出る。`!model` と `!mode` は DM だけ |

モデルと権限モードの切り替えは次の作業から効き、再起動しても残ります。「設定ファイルの値に戻す」を選ぶまで、`config.yaml` の値より優先します。

ボタンとセレクトはオーナー（`owner_id`）だけが使えます。例外は、チャンネルの依頼から出た質問と、メンバーの依頼から出た許可のボタンで、頼んだ本人も押せます。実行に失敗した項目には「もう一度」が出ます。

### ほかの人の依頼

見張る対象のチャンネルで bot をメンションした人には、運営メンバーでなくても返事をします（[ADR](docs/adr/20261224150000-answer-anyone.md)）。bot と Webhook には返しません。

- 使えるのは、頼んだ人が Discord で見られるチャンネルの読み取り・`WebSearch`・返信と、頼んだ人への質問だけです。ファイル・`gh`・ほかの MCP は使えず、あなたに許可の DM も届きません。
- 操作や、運営が決めることを頼まれたら、できないことを返事し、頼みはボードの項目になります。
- 受けるのは 1 時間に 1 人 10 件、全体で 30 件までです（`discord.guests` で変えられます）。あなたの依頼とは別に動くので、待たせません。
- Claude Code が渡すアカウントのメールアドレスは、会話に入れません。返事に出たときは伏せます。

### メンバーの依頼

運営メンバーの依頼は、あなたの依頼と同じ `allowed_tools` と権限モード（`!mode` の切り替えも）で動かし、危険なものだけを防ぎます（[ADR](docs/adr/20261227224051-members-share-owner-rights.md)）。信頼できる人だけを足してください。

- メンバーを変えるには、DM で本体に頼みます（[ADR](docs/adr/20261227224344-change-members-by-button.md)）。本体が名前から user ID を調べ、提案を DM に出します。名前は本人が変えられるので、user ID とユーザー名も見て、ボタンを押してください。押すと次の依頼から効き、再起動しても残ります。
- `config.yaml` の `discord.member_ids` に書いた人もメンバーです。同じ人をボタンで足すか外すかしたら、そちらを優先します。`config.yaml` は書き換えません。今のメンバーは `assie members` で見られます。
- 外した人の依頼が順番を待っていたら、動かさずに断ります。動いている作業は最後まで進み、道具の許可はあなたの DM で尋ねます。すでにチャンネルに出ている許可のボタンは、あなただけが押せます。
- 頼めるのは、見張る対象のチャンネルで bot をメンションしたときだけです。DM・項目のボタン・`!` のコマンドは、オーナーだけのままです。
- 本体が頼んだ人に決めてほしいことは、依頼への返信としてボタン付きで尋ねます（[ADR](docs/adr/20261224111422-ask-in-channel.md)）。答えられるのは、頼んだ本人とあなただけです。答えはその人の会話に届き、だれが答えても権限は広がりません。道具の許可と、下に挙げた承認が要ることの代わりにはなりません。`allowed_tools` に `assie ask *` を足していないと、質問を出す前に、その許可も尋ねます。
- 次のものは、`allowed_tools` や権限モードで許していても、拒否の規則で断ります。
  - 個人のアカウントにつながる MCP（claude.ai のコネクタと Artifacts・Thunderbird・Discord・ブラウザや画面の操作）
  - `state_dir`・設定ファイル・Claude Code の設定と会話の記録・ほかの実行の一時ファイル・鍵や認証情報のファイル・`~/Library` の読み書きと、`claude.workdir` の `.claude/settings*.json`・`.mcp.json` の書き換え
  - `gh` の認証と設定・シークレット・リポジトリの削除や設定・Issue などの削除・`gh api` での書き込みと、force push、`launchctl`・`claude`・`osascript`、`assie deploy`
- 規則は、コマンドとファイルの場所の文字を見て断るので、スクリプトの中や別の書き方までは止められません。運営の外への送信、お金・契約・採否の約束、権限の付与、設定・ルーティン・知見メモの変更なども、頼まれてもしないよう本体に伝えます。発言は通知としても読むので、あなたの判断か作業が要ることだけがボードに載ります。
- 許していない道具を使うときは、依頼への返信として、そのチャンネルのボタンで頼んだ本人に許可を尋ねます（[ADR](docs/adr/20261227231313-ask-requester-for-permission.md)）。押せるのは本人とあなただけで、中身はチャンネルの全員に見えます。設定・認証情報・マージや `main` への push などに関わるものと MCP は、だれの依頼かを添えて、あなたの DM で尋ねます。Claude Code の設定の `ask` と `deny` に当たるものも、あなたに尋ねます。bot には `Embed Links` と `Attach Files` の権限が要るので、前に招待した bot にも足してください。`!mode` で `auto` にすると、尋ねることはほとんどなくなります。
- 返事はそのチャンネルにだけ届きます。あなたの DM に届くのは、許可の確認・ボードの項目と、失敗して返事ができなかったときの知らせだけです。
- 環境変数は渡しません。Claude Code と `gh` は、ログインして使っている必要があります。設定ファイルの `deny` と `ask` の規則は効きますが、フックとサンドボックスの設定は効きません。フックで止めている操作は、`deny` にも書いてください。
- 会話は人ごと・チャンネルごとに分け、あなたの会話とは混ざりません。
- 本体が読めるファイルは、返事に出せます。`gh` はあなたの認証で動くので、許しているコマンドは、あなた個人のリポジトリにも使えます。運営のリポジトリだけを使うよう本体に伝えますが、仕組みでは止めません。

### 作業の順番

会話は場所ごと（あなたの DM、チャンネルと人の組ごと）、承認後の実行は項目ごとに、並行で動きます（[ADR](docs/adr/20261227223842-parallel-conversations.md)）。長い作業や、許可の答えを待つ作業があっても、ほかの依頼は待ちません。同じ会話の中では1つずつ動き、待つ間に続けて送った依頼は、まとめて1通で返ります。

チャンネルの依頼と承認後の実行は、合わせて 3 つ（`claude.parallel`）まで同時に動き、超えた分は届いた順に待ちます。許可の答えを待っている作業は数えません。あなたの DM はこの数に入らず、混んでいてもすぐに始まります。ほかの人の依頼は、別に1つずつ動きます。

DM で頼んだ作業の間に送った DM は、終わりを待たずに本体へ渡り、その DM への返信で答えが届きます。答えのないまま作業が終わったら、そのことがその DM への返信で届くので、作業の返事にも答えがなければ送り直してください。渡るのは、動いているコマンドなどが1つ終わったときです。会話の引き継ぎを書いている間や、質問のボタンで答えたとき、モデル・権限モードの切り替えのあとに送ったときは、順番を待ちます。

ルーティンも別に1つずつ動くので、長いルーティンの間も依頼に返事ができます。

macOS では、あなたとの DM の会話のほか（チャンネルの依頼・承認後の実行・ルーティン）は、`claude.workdir` とその下にある git のチェックアウトで、commit・ブランチの切り替え・stash・pull ができません（`Operation not permitted` で失敗します）。同時に動く作業が混ざらないようにするためです。`git fetch` と、`git worktree add` で作った別の worktree での作業はできます。ファイルの書き換えは止めないので、同じファイルや Issue を直す項目は、続けて承認せず、1つ終わってから次を承認してください。Claude Code のサンドボックスを有効にしているときの Bash と、macOS 以外では、この仕組みは働かず、本体への指示だけになります。

会話は DM とチャンネルごとに続きます。会話が長くなったら（`rotate_at`）、本体が引き継ぎを書いて新しい会話に移ります。記録が消えた、長すぎるなどで会話を続けられなくなったら、自動で新しい会話に切り替え、前の話を覚えていないことがあると返事に添えます（[ADR](docs/adr/20261224132715-start-over-automatically.md)）。使用量の上限や障害で失敗しただけなら、会話は続きます。反応のない項目は 3 日（`board.expire_after`）で「反応なし」として閉じます。答えのない質問も、同じ期間がたつと消えます。ルーティンは、前に出した質問とその答えを、尋ねてか答えてから同じ期間は見て動くので、同じことを尋ね直しません。

## 設定

[config.example.yaml](config.example.yaml) に全項目と説明があります。主なものは次のとおりです。

| 項目 | 中身 |
| --- | --- |
| `purpose` | 拾うものの基準。読み手と内省役に渡る |
| `context_commands` | 内省役に渡す材料（読み取りだけのコマンド。Issue の一覧など）。すでに扱っている話を上げないために使う |
| `routines` | `every`（5 分以上）・`at`（`HH:MM`、`days` で曜日）・`after_gap`（5 分以上）のどれか 1 つで本体に届ける指示。`after_gap: 30m` は、電源断・クラッシュ・スリープで 30 分より長く止まっていたら、動き出して数分たち、その間の未読を消化したあとに 1 回動く。いつからいつまで止まっていたかも本体に渡す（[ADR 20261224093308](docs/adr/20261224093308-routine-after-gap.md)）。報告がなければ DM は来ない。同じ名前でも時刻の指定が違えば別のルーティンとして動く。書き方に誤りのある項目は飛ばし、理由を DM で一度知らせる（ほかのルーティンは動く） |
| `state_dir/routines.yaml` | DM で「毎朝〜して」と頼むと、本体が `assie routines add` で常駐プロセスに頼み、ここにルーティンを書く（書く前に DM で許可を聞く）。手で直してもよい。毎分読み直すので再起動は要らない |
| `claude.parallel` | チャンネルの依頼と承認後の実行を、合わせていくつまで同時に動かすか（既定 3）。変えたら `assie deploy` を打つ |
| `claude.allowed_tools` | 本体に確認なしで許す道具。ほかの道具は `ask_permission` が真なら DM で尋ねる。`permission_mode` とともに本体を動かすたびに読み直すので、再起動は要らない |

## データの置き場所

`state_dir`（既定 `~/.local/state/assie`）。

| ファイル | 中身 |
| --- | --- |
| `state.json` | ボード・答えを待っている質問・ルーティンが最近出した質問と答え・未処理の通知・チャンネルと DM のカーソル・本体の会話 ID と引き継ぎ・DM で切り替えたモデルと権限モード・DM のボタンで変えた運営メンバー・エラーに付けた状態・最後に動いていた時刻と、止まっていた時間 |
| `supervisor.lock`・`daemon.lock` | 同じ `state_dir` で `assie daemon` とその子プロセスを2つ動かさないためのロック。残っていても次の起動は妨げない |
| `watch.lock`・`watch.json` | 見張りを2つ動かさないためのロックと、見張りの記録（最後に応答があった時刻・再起動を試したか・まだ送れていない知らせ・最近のエラーの時刻・種類・状態） |
| `worker/` | 動いている版の実行ファイルの写し。入れ替えに失敗したときに戻すために使う |
| `state.json.previous` | 入れ替えの直前の `state.json` の控え。新しい版が落ち着いたら消える。戻した古い版が `state.json` を読めないときだけ使う |
| `fetch.sock` | 本体が Discord を読む `assie fetch` の問い合わせを受ける unix socket |
| `query.sock` | `assie board`・`ask`・`routines`・`notes`・`members`・`errors`（それぞれの操作も）・`status`・`deploy` の問い合わせと、作業の途中で届いた DM への返事を受ける unix socket |
| `permission.sock` | 権限の確認を受ける unix socket（本体の claude から起動される `assie permission-mcp` がつなぐ） |
| `notes.md` | 知見メモ（判定の記録とオーナーの好み）。手で直してよい |
| `principles.md` | あれば、同梱の行動原則の代わりに本体へ渡す |

## 開発

開発に参加する人は [CONTRIBUTING.md](CONTRIBUTING.md) を読んでください。

## ライセンス

[MIT](LICENSE)
