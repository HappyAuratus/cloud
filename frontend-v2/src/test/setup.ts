import '@testing-library/jest-dom/vitest'
import { cleanup } from '@testing-library/react'
import { afterEach } from 'vitest'

afterEach(cleanup)
// The current team is chosen once per page load and remembered per browser; each test is a new load.
// Imported lazily: a static import here would load the module before a test file's vi.mock applies.
afterEach(async () => {
  const { resetPinnedTenant } = await import('@/app/auth/current-tenant')
  resetPinnedTenant()
  try {
    for (const key of Object.keys(window.localStorage)) {
      if (key.startsWith('ora.currentTenant:')) window.localStorage.removeItem(key)
    }
  } catch {
    // Storage may be refused; nothing was remembered then.
  }
})

// jsdom lacks the layout APIs cmdk's searchable menus call; they only need to exist.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
}
Element.prototype.scrollIntoView ??= () => {}
window.matchMedia ??= (query: string): MediaQueryList => ({
  matches: false, media: query, onchange: null,
  addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false,
})
