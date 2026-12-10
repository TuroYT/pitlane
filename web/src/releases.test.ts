import { describe, expect, it } from 'vitest'
import { fromRows, safeUrl, toRows } from './releases'

describe('toRows / fromRows', () => {
  const cfg = {
    sections: [
      { type: 'feat', section: 'Features' },
      { type: 'chore', section: 'Chores', hidden: true },
    ],
    bump: { feat: 'minor', fix: 'patch' } as const,
  }

  it('has one row per commit type, sections first', () => {
    expect(toRows({ sections: cfg.sections, bump: { ...cfg.bump } })).toEqual([
      { type: 'feat', title: 'Features', hidden: false, bump: 'minor' },
      { type: 'chore', title: 'Chores', hidden: true, bump: 'none' },
      { type: 'fix', title: '', hidden: false, bump: 'patch' },
    ])
  })

  it('round-trips', () => {
    const c = { sections: cfg.sections, bump: { ...cfg.bump } }
    expect(fromRows(toRows(c))).toEqual(c)
  })

  it('drops rows without a type and cleans the rest', () => {
    expect(
      fromRows([
        { type: ' FEAT ', title: ' Features ', hidden: false, bump: 'minor' },
        { type: '', title: 'Nothing', hidden: false, bump: 'major' },
        { type: 'ci', title: '', hidden: true, bump: 'none' },
      ]),
    ).toEqual({ sections: [{ type: 'feat', section: 'Features' }], bump: { feat: 'minor' } })
  })
})

describe('safeUrl', () => {
  it('only lets https links through', () => {
    expect(safeUrl('https://github.com/a/b')).toBe('https://github.com/a/b')
    expect(safeUrl('javascript:alert(1)')).toBeUndefined()
    expect(safeUrl('http://x')).toBeUndefined()
    expect(safeUrl('https://x/"onmouseover=')).toBeUndefined()
    expect(safeUrl(undefined)).toBeUndefined()
  })
})
