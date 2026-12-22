# Changelog

## [v0.1.1](https://github.com/gopherconjp/discord-agent/compare/v0.1.0...v0.1.1) - 2026-12-22

## [v0.1.0](https://github.com/gopherconjp/discord-agent/commits/v0.1.0) - 2026-12-22

- golangci-lint と go-arch-lint を入れ、bot トークンの漏えい経路と承認画面の切り詰めを直す by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/2
- launchd から discord-agent を直接起動し、ログイン項目に sh と出ないようにする by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/3
- allowed_tools と permission_mode を再起動なしで反映する by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/4
- 開発者向けの情報を CONTRIBUTING.md に移し、ADR の一覧表をやめ、MIT ライセンスを付ける by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/6
- 読み手に直前の発言を渡して短い進捗報告を拾い、eval を YAML と LLM の採点で回す by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/5
- claude が動いている間は入力中を出して、作業中だと分かるようにする by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/7
- tagpr と GoReleaser でバイナリを Release に載せ、gh release download で入れて更新する by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/8
- tagpr がラベルを読めるよう issues の権限を足す by @rin2yh in https://github.com/gopherconjp/discord-agent/pull/10
