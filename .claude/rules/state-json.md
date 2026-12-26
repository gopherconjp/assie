---
paths:
  - "internal/app/store/**"
---

# state.json の形

`state.json` に書く型を変えるときは、項目を足すだけにするなど、1 つ前の版が読める変え方にする。入れ替えに失敗して戻した古い版が、新しい版の書いた `state.json` を読む。JSON として読めれば控えには戻らないので、項目の意味を変えると、誤りに気付かないまま動く（[ADR 20261223224601](../../docs/adr/20261223224601-swap-daemon-under-parent.md)）。
