import type { Register } from 'claude-code'

export const register: Register = on => {
  on('prompt.context', async ($, e, next) => {
    const kept = await next({ ...e, blocks: e.blocks.filter(b => b.name !== 'userEmail') })
    return { ...kept, blocks: kept.blocks.filter(b => b.name !== 'userEmail') }
  }).catch(() => ({ blocks: [] }))
}
