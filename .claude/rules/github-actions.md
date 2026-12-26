---
paths:
  - ".github/workflows/**"
---

# GitHub Actions

action は、`uses:` に版のタグを書き、コミットを `.github/workflows/actions.lock` で固定する。`uses:` を変えたら `mise run actions-lock` で作り直し、一緒にコミットする（`gh auth login` が要る。[ADR 20261226042901](../../docs/adr/20261226042901-actions-lock.md)）。
