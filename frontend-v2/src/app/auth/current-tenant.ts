import { useGetApiV1MeTenants, type getApiV1MeTenants } from '@/api/me/me'

type TenantPage = Awaited<ReturnType<typeof getApiV1MeTenants>>

const STORAGE_PREFIX = 'ora.currentTenant:'

/** The signed-in account; the remembered team is per account, so another login here starts afresh. */
let account = ''

/** Where this browser remembers the account's current team. */
export const tenantStorageKey = (userId: string) => STORAGE_PREFIX + userId

/**
 * Sets the signed-in account, before any page reads its teams. A different account forgets the
 * team this page load was working in.
 */
export function setTenantAccount(userId: string) {
  if (userId === account) return
  account = userId
  pinned = ''
}

/** The team this account used last in this browser, or '' when none is remembered or storage is unavailable. */
export function rememberedTenant(): string {
  if (!account) return ''
  try {
    return window.localStorage.getItem(tenantStorageKey(account)) ?? ''
  } catch {
    return ''
  }
}

/**
 * Records the team to open next. It is a per-browser preference, not server state: it only decides
 * which team the shell shows, never what the user may do (self-serve teams D5).
 */
export function rememberTenant(id: string) {
  if (!account) return
  try {
    window.localStorage.setItem(tenantStorageKey(account), id)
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

/**
 * The team this page load works in. It is chosen once, from the remembered team or else the
 * server's first, and remembered so the next load opens it too. It changes only when the user
 * switches (which reloads the app) or no longer belongs to it: the list is sorted by name, so a
 * rename must not move the current team to another one.
 */
let pinned = ''

/** Forgets this page load's team and account; only tests need it, since a real switch reloads the app. */
export function resetPinnedTenant() {
  pinned = ''
  account = ''
}

/** Puts this page load's team first, choosing and remembering it on the first list it sees. */
export function pinCurrent(page: TenantPage): TenantPage {
  if (!page.items.some((t) => t.id === pinned)) {
    const remembered = rememberedTenant()
    pinned = page.items.some((t) => t.id === remembered) ? remembered : (page.items[0]?.id ?? '')
    if (pinned) rememberTenant(pinned)
  }
  return currentFirst(page, pinned)
}

const select = (page: TenantPage) => pinCurrent(page)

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
  pinned = id
  navigation.assign('/')
}
