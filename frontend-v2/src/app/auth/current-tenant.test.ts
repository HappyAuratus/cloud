import { afterEach, describe, expect, it, vi } from 'vitest'
import { currentFirst, rememberTenant, rememberedTenant } from './current-tenant'

const team = (id: string) => ({ id, name: id, status: 'active', role: 'member' })
const page = { items: [team('a'), team('b'), team('c')], nextCursor: '' }

describe('current team', () => {
  afterEach(() => {
    window.localStorage.clear()
    vi.restoreAllMocks()
  })

  it('puts the remembered team first and keeps the others in order', () => {
    expect(currentFirst(page, 'c').items.map((t) => t.id)).toEqual(['c', 'a', 'b'])
    expect(currentFirst(page, 'a')).toBe(page)
  })

  it('falls back to the first team when the remembered one is gone', () => {
    expect(currentFirst(page, 'gone')).toBe(page)
    expect(currentFirst(page, '')).toBe(page)
  })

  it('remembers per browser and survives storage that refuses access', () => {
    rememberTenant('b')
    expect(rememberedTenant()).toBe('b')
    expect(currentFirst(page).items[0].id).toBe('b')
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('denied') })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('denied') })
    expect(() => rememberTenant('c')).not.toThrow()
    expect(rememberedTenant()).toBe('')
  })
})
