import type { ReleaseBump, ReleaseConfig } from './api'

/** One line of the configuration table: a commit type, its changelog
 * section and the bump it asks for. */
export interface TypeRow {
  type: string
  /** '' = the type has no section. */
  title: string
  hidden: boolean
  bump: ReleaseBump
}

/** Merges the sections and the bump rules of a configuration, one row per
 * commit type: the sections in their order, then the types that only bump. */
export function toRows(cfg: Pick<ReleaseConfig, 'sections' | 'bump'>): TypeRow[] {
  const rows: TypeRow[] = cfg.sections.map((s) => ({
    type: s.type,
    title: s.section,
    hidden: !!s.hidden,
    bump: cfg.bump[s.type] ?? 'none',
  }))
  const known = new Set(rows.map((r) => r.type))
  for (const [type, bump] of Object.entries(cfg.bump)) {
    if (!known.has(type)) rows.push({ type, title: '', hidden: false, bump })
  }
  return rows
}

/** The inverse of toRows. Rows without a type are dropped. */
export function fromRows(rows: TypeRow[]): Pick<ReleaseConfig, 'sections' | 'bump'> {
  const sections: ReleaseConfig['sections'] = []
  const bump: Record<string, ReleaseBump> = {}
  for (const r of rows) {
    const type = r.type.trim().toLowerCase()
    if (!type) continue
    if (r.title.trim()) sections.push({ type, section: r.title.trim(), ...(r.hidden ? { hidden: true } : {}) })
    if (r.bump !== 'none') bump[type] = r.bump
  }
  return { sections, bump }
}

/** A link from GitHub's API, only if it is a plain https URL. */
export function safeUrl(u: string | undefined): string | undefined {
  return u && /^https:\/\/[^\s"'<>]+$/.test(u) ? u : undefined
}

export const levelLabel: Record<string, string> = {
  major: 'major',
  minor: 'minor',
  patch: 'patch',
  initial: 'first release',
  'release-as': 'Release-As footer',
  none: 'no release',
}
