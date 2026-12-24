# Changelog

## [v0.7.5](https://github.com/gopherconjp/assie/compare/v0.7.4...v0.7.5) - 2026-12-24

- モデルに渡す文とスキーマを internal/prompt に分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/141
- notes.md と routines.yaml の読み書きを internal/sharedfile に分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/142
- 質問の保存と同期を Agent から questionBook に分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/143
- 常駐プロセスの見張りを足し、状態を画面（assie-dashboard）に送れるようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/146

## [v0.7.4](https://github.com/gopherconjp/assie/compare/v0.7.3...v0.7.4) - 2026-12-24

- 作業の途中で届いた DM への返事が届かないことがあるのを直す by @rin2yh in https://github.com/gopherconjp/assie/pull/140
- 入れ替えの間に、届いたイベントを親を通じて渡し合うのをやめる by @rin2yh in https://github.com/gopherconjp/assie/pull/139

## [v0.7.3](https://github.com/gopherconjp/assie/compare/v0.7.2...v0.7.3) - 2026-12-24

- 続けられない会話を Bot が自分で始め直し、!reset と !reflect をなくす by @rin2yh in https://github.com/gopherconjp/assie/pull/130
- コマンドを対象と操作で分け、フラグで操作を選ぶ形をなくす by @rin2yh in https://github.com/gopherconjp/assie/pull/128
- 待っている新しい版が落ちたら、古い版が終わるのをやめる by @rin2yh in https://github.com/gopherconjp/assie/pull/133
- 返事を済ませたオーナーのチャンネルでの依頼を、起動し直しのあとに読み直さない by @rin2yh in https://github.com/gopherconjp/assie/pull/134
- assie status に親プロセスの版を出す by @rin2yh in https://github.com/gopherconjp/assie/pull/135

## [v0.7.2](https://github.com/gopherconjp/assie/compare/v0.7.1...v0.7.2) - 2026-12-24

- 取り込みの列に流す値を型で区別する by @rin2yh in https://github.com/gopherconjp/assie/pull/119
- 会話の待ち行列を 1 つの型にまとめ、exchange から Agent を外す by @rin2yh in https://github.com/gopherconjp/assie/pull/123
- 問い合わせの引数を、種類ごとの型に分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/120
- 止める合図で終わる ctx と終わらない ctx を引数で分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/125
- スリープと長い見回りで、ルーティンと期限切れの時刻がずれるのを直す by @rin2yh in https://github.com/gopherconjp/assie/pull/129

## [v0.7.1](https://github.com/gopherconjp/assie/compare/v0.7.0...v0.7.1) - 2026-12-24

- 説明のあとに NO_REPORT を付けたルーティンの返事を DM に送らない by @rin2yh in https://github.com/gopherconjp/assie/pull/113
- チャンネルで頼んだ運営メンバー本人に、選択ボタンで尋ねる by @rin2yh in https://github.com/gopherconjp/assie/pull/105
- bot だけのロールへのメンションだけを依頼として受ける by @rin2yh in https://github.com/gopherconjp/assie/pull/121
- 一覧にない人のメンションに返事が返らない不具合を直す by @rin2yh in https://github.com/gopherconjp/assie/pull/122

## [v0.7.0](https://github.com/gopherconjp/assie/compare/v0.6.0...v0.7.0) - 2026-12-24

- 実行ファイルの版を出す assie version を足す by @rin2yh in https://github.com/gopherconjp/assie/pull/100
- 作業中に届いた DM を、動いている claude に渡して先に返事をする by @rin2yh in https://github.com/gopherconjp/assie/pull/98
- 止まっていたあとに 1 回だけ動くルーティンを足す by @rin2yh in https://github.com/gopherconjp/assie/pull/103
- 選んだ運営メンバーのメンションに、オーナーのボタンを待たずに返事をする by @rin2yh in https://github.com/gopherconjp/assie/pull/104
- assie deploy で、動いている作業を切らずに常駐プロセスを新しい版へ入れ替える by @rin2yh in https://github.com/gopherconjp/assie/pull/101

## [v0.6.0](https://github.com/gopherconjp/assie/compare/v0.5.0...v0.6.0) - 2026-12-23

- Chat のメソッドが受け取った ctx を使い、Bot から ctx のフィールドをなくす by @rin2yh in https://github.com/gopherconjp/assie/pull/88
- 発言の順序と、項目の種類・状態の表示名を store に寄せる by @rin2yh in https://github.com/gopherconjp/assie/pull/91
- 知見メモと routines.yaml を、常駐プロセスに版を渡して書く by @rin2yh in https://github.com/gopherconjp/assie/pull/92
- agent.go を、通知の消化・項目・ルーティンのファイルに分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/94
- 返事の送り先を型で表し、チャンネル ID がなければ DM に送らず誤りにする by @rin2yh in https://github.com/gopherconjp/assie/pull/95
- ルーティンから、共有のチェックアウトの commit とブランチの切り替えをできなくする by @rin2yh in https://github.com/gopherconjp/assie/pull/96

## [v0.5.0](https://github.com/gopherconjp/assie/compare/v0.4.0...v0.5.0) - 2026-12-23

- 内省役の出力の種類に型と定数を付け、JSON Schema を Go の値から組み立てる by @rin2yh in https://github.com/gopherconjp/assie/pull/79
- state.json に書けないときは変更を残してやり直し、View は状態を写して渡す by @rin2yh in https://github.com/gopherconjp/assie/pull/80
- ルーティンの at と days の解釈を 1 か所にまとめ、schedule.Due から文字列の解釈をなくす by @rin2yh in https://github.com/gopherconjp/assie/pull/81
- 済んだ質問を DM から消し、要らなくなった質問を本体が取り下げられるようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/82
- 権限の読み直しを、Agent から小さい型に分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/83
- 起動時の復旧を agent.New から分け、失敗したら daemon をエラーで終える by @rin2yh in https://github.com/gopherconjp/assie/pull/84
- ルーティンが長く動いていても、DM とチャンネルの依頼に返事をする by @rin2yh in https://github.com/gopherconjp/assie/pull/89

## [v0.4.0](https://github.com/gopherconjp/assie/compare/v0.3.0...v0.4.0) - 2026-12-23

- ボタンの CustomID の組み立てと読み取りを、1つのファイルにまとめる by @rin2yh in https://github.com/gopherconjp/assie/pull/72
- 消化のきっかけを、Agent から小さい型に分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/73
- Bot が Agent を、使う分だけのインターフェース越しに持つようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/75
- 本体のモデルと権限モードを DM のセレクトで切り替え、コマンドをメニューのボタンで出せるようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/76
- socket を開けなければ daemon をエラーで終え、動いている作業が終わるまで socket を閉じない by @rin2yh in https://github.com/gopherconjp/assie/pull/78
- 材料コマンドの実行を、Agent から小さい型に分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/77

## [v0.3.0](https://github.com/gopherconjp/assie/compare/v0.2.1...v0.3.0) - 2026-12-23

- チャンネルの `!board` と `!skip` の結果を DM にだけ送る by @rin2yh in https://github.com/gopherconjp/assie/pull/35
- 承認した項目の値に改行があっても、実行のプロンプトで欄の区切りが崩れないようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/34
- 停止中に作られたフォーラム投稿の最初の発言を、起動後に取り込む by @rin2yh in https://github.com/gopherconjp/assie/pull/36
- 本体が選択肢をボタンで尋ね、答えを会話で受け取れるようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/37
- 消化が止まったら Bot が原因を見分けて進み、`!skip` をなくす by @rin2yh in https://github.com/gopherconjp/assie/pull/38
- ルーティンの実行中にも、選択肢のボタンでオーナーに尋ねられるようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/40
- 消化の障害が長引いたら、オーナーの DM に一度だけ知らせる by @rin2yh in https://github.com/gopherconjp/assie/pull/41
- 日付をまたいでも、at のルーティンを時刻から 1 時間以内なら動かす by @rin2yh in https://github.com/gopherconjp/assie/pull/42
- 相対パスの state_dir を絶対パスに直し、claude から呼ぶ道具が socket を見つけられるようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/44
- ファイルだけの DM を空の依頼にせず、添付のファイル名を添えて本体に渡す by @rin2yh in https://github.com/gopherconjp/assie/pull/45
- 書き方に誤りのあるルーティンだけを飛ばして DM で知らせ、名前と時刻の指定の組で見分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/43
- パスだけを持つ型を Config から分け、ask_permission を既定値込みのメソッドから読む by @rin2yh in https://github.com/gopherconjp/assie/pull/66
- 文字数で切る処理を clip にまとめ、切り方を名前で区別する by @rin2yh in https://github.com/gopherconjp/assie/pull/64
- 後始末を専用の ticker で回し、周期と期限に名前を付ける by @rin2yh in https://github.com/gopherconjp/assie/pull/67
- 名前を assie に揃える（破壊的な変更） by @rin2yh in https://github.com/gopherconjp/assie/pull/65
- ボードの項目を、ボタン付きのまま DM に出し直せるようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/46
- store.Update に渡す関数を、変えたかどうかを返す形にする by @rin2yh in https://github.com/gopherconjp/assie/pull/68
- 会話の場所（turn）の mutex とフィールドを、turn のメソッドだけがさわるようにする by @rin2yh in https://github.com/gopherconjp/assie/pull/69
- 権限の確認を Bot から分け、bot.go を役目ごとのファイルに分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/70
- 知見メモの読み書きを、Agent から小さい型に分ける by @rin2yh in https://github.com/gopherconjp/assie/pull/71

## [v0.2.1](https://github.com/gopherconjp/discord-agent/compare/v0.2.0...v0.2.1) - 2026-12-23

- PR に mutation testing（gomu）の結果をコメントする by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/24
- 起動時の取り込みで、チャンネルの場所にカテゴリ名を出さない by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/29
- 同じ state_dir の daemon を2つ動かせないようにする by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/30

## [v0.2.0](https://github.com/gopherconjp/discord-agent/compare/v0.1.0...v0.2.0) - 2026-12-23

- モデルに渡す時刻を手元の時間帯で出す by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/17
- 常駐の起動を daemon サブコマンドにし、1 つの CLI に揃える by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/20
- 本体が登録済みのルーティンと今の設定を CLI で確かめられるようにする by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/18
- 会話で済んだボードの項目を本体が CLI で閉じられるようにする by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/19
- CLI の名前を assie にする by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/21
- CLI のコマンドとフラグを cobra で処理する by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/23

## [v0.1.0](https://github.com/gopherconjp/discord-agent/commits/v0.1.0) - 2026-12-22

- golangci-lint と go-arch-lint を入れ、bot トークンの漏えい経路と承認画面の切り詰めを直す by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/2
- launchd から discord-agent を直接起動し、ログイン項目に sh と出ないようにする by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/3
- allowed_tools と permission_mode を再起動なしで反映する by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/4
- 開発者向けの情報を CONTRIBUTING.md に移し、ADR の一覧表をやめ、MIT ライセンスを付ける by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/6
- 読み手に直前の発言を渡して短い進捗報告を拾い、eval を YAML と LLM の採点で回す by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/5
- claude が動いている間は入力中を出して、作業中だと分かるようにする by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/7
- tagpr と GoReleaser でバイナリを Release に載せ、gh release download で入れて更新する by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/8
- tagpr がラベルを読めるよう issues の権限を足す by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/10
