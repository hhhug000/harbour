/** What a new project's setup remembers while the browser is away at GitHub. */
export interface Draft {
  name: string
  custom: string | null
  subdomain: string
  org: string
}

const key = "new-project"

export function keepDraft(draft: Draft) {
  sessionStorage.setItem(key, JSON.stringify({ draft, at: Date.now() }))
}

/** The draft, unless it was left behind a while ago. */
export function savedDraft(): Draft | null {
  try {
    const saved = JSON.parse(sessionStorage.getItem(key) ?? "null") as { draft: Draft; at: number } | null
    return saved && Date.now() - saved.at < 15 * 60_000 ? saved.draft : null
  } catch {
    return null
  }
}

export const forgetDraft = () => sessionStorage.removeItem(key)
