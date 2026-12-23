# Changelog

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
