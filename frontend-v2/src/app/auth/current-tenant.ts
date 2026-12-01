import { useGetApiV1MeTenants, type getApiV1MeTenants } from '@/api/me/me'

type TenantPage = Awaited<ReturnType<typeof getApiV1MeTenants>>

const STORAGE_KEY = 'ora.currentTenant'

/** The team this browser used last, or '' when none is remembered or storage is unavailable. */
export function rememberedTenant(): string {
  try {
    return window.localStorage.getItem(STORAGE_KEY) ?? ''
  } catch {
    return ''
  }
}

/**
 * Records the team to open next. It is a per-browser preference, not server state: it only decides
 * which team the shell shows, never what the user may do (self-serve teams D5).
 */
export function rememberTenant(id: string) {
  try {
    window.localStorage.setItem(STORAGE_KEY, id)
  } catch {
    // Without storage the shell falls back to the first team, which is still a valid choice.
  }
}

/**
 * Orders the memberships so the current team comes first: the remembered one when the user still
 * belongs to it, otherwise the server's first. Pages read `items[0]` as "the team on screen".
 */
export function currentFirst(page: TenantPage, remembered = rememberedTenant()): TenantPage {
  const i = page.items.findIndex((t) => t.id === remembered)
  if (i <= 0) return page
  return { ...page, items: [page.items[i], ...page.items.slice(0, i), ...page.items.slice(i + 1)] }
}

const select = (page: TenantPage) => currentFirst(page)

/**
 * The caller's memberships with the current team first. A user may belong to several teams; every
 * page works in the current one, which the team switcher changes.
 */
export function useMyTenants() {
  return useGetApiV1MeTenants(undefined, { query: { select } })
}

/** The full-page navigation switching teams uses; tests replace it. */
export const navigation = { assign: (url: string) => window.location.assign(url) }

/** Opens another team: remembered for next time, and the whole app reloads into it. */
export function switchTenant(id: string) {
  rememberTenant(id)
  navigation.assign('/')
}
