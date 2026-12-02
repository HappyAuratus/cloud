import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient } from '@tanstack/react-query'
import { AxiosError, type InternalAxiosRequestConfig } from 'axios'
import { createMemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { demoUser, fakeBackend } from '@/test/backend'
import { App } from '../app'
import { navigation, rememberedTenant, tenantStorageKey } from '../auth/current-tenant'
import { routes } from '../routes'

let client: QueryClient
const renderAt = (path: string) => render(<App client={client} router={createMemoryRouter(routes, { initialEntries: [path] })} />)

const research = { id: '00000000-0000-4000-8000-0000000000aa', name: '研发部', status: 'active', role: 'owner' }
const ops = { id: '00000000-0000-4000-8000-0000000000bb', name: '运维部', status: 'active', role: 'member' }

type Request = { method?: string; url?: string; data?: unknown; headers?: Record<string, unknown>; timeout?: number }

function serve(state: { tenants: object[]; providers: object; me?: object }, seen: Request[], extra: (c: Request) => { status: number; data?: unknown } | undefined = () => undefined) {
  fakeBackend((c) => {
    seen.push({ method: c.method, url: c.url, data: c.data, headers: { ...c.headers }, timeout: c.timeout })
    if (c.url === '/api/v1/me') return { status: 200, data: state.me ?? demoUser }
    if (c.url === '/api/v1/me/tenants') return { status: 200, data: { items: state.tenants, nextCursor: '' } }
    if (c.url === '/auth/providers') return { status: 200, data: state.providers }
    return extra(c)
  })
}

describe('self-serve teams', () => {
  let assigned: string[]
  beforeEach(() => {
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) { this.setAttribute('open', '') }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) { this.removeAttribute('open') }
    assigned = []
    vi.spyOn(navigation, 'assign').mockImplementation((url) => { assigned.push(url) })
  })
  afterEach(() => {
    window.localStorage.clear()
    vi.restoreAllMocks()
  })

  it('creates the first team from the no-team screen and opens it', async () => {
    const seen: Request[] = []
    serve({ tenants: [], providers: { providers: ['huawei-idaas'], selfServeTeams: true } }, seen, (c) =>
      c.url === '/api/v2/tenants' && c.method === 'post' ? { status: 201, data: { tenant: { ...research } } } : undefined)
    renderAt('/')
    expect(await screen.findByRole('heading', { name: '还没有加入团队' })).toBeInTheDocument()
    expect(screen.getByText(/邀请链接，打开链接即可加入/)).toBeInTheDocument()
    await userEvent.type(await screen.findByLabelText('团队名称'), ' 研发部 ')
    await userEvent.click(screen.getByRole('button', { name: '创建团队' }))
    await waitFor(() => expect(assigned).toEqual(['/']))
    const post = seen.find((r) => r.url === '/api/v2/tenants')!
    expect(JSON.parse(String(post.data))).toEqual({ name: '研发部' })
    expect(post.headers?.['Idempotency-Key']).toMatch(/^[0-9a-f-]{36}$/)
    expect(rememberedTenant()).toBe(research.id)
  })

  it('offers no team creation where the server turned it off, and points the email login at its invitations', async () => {
    serve({ tenants: [], providers: { providers: ['email'], selfServeTeams: false } }, [])
    renderAt('/')
    expect(await screen.findByText('要加入已有团队，请联系团队管理员按邮箱邀请你。')).toBeInTheDocument()
    expect(screen.queryByLabelText('团队名称')).not.toBeInTheDocument()
  })

  it('opens the remembered team and switches to another from the rail', async () => {
    window.localStorage.setItem(tenantStorageKey(demoUser.id), ops.id)
    serve({ tenants: [research, ops], providers: { providers: ['email'], selfServeTeams: true } }, [])
    renderAt('/')
    await userEvent.click(await screen.findByRole('button', { name: '当前团队：运维部' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: /研发部/ }))
    expect(rememberedTenant()).toBe(research.id)
    expect(assigned).toEqual(['/'])
  })

  it('tells the last owner to hand over before leaving', async () => {
    const seen: Request[] = []
    serve({ tenants: [research], providers: { providers: ['email'], selfServeTeams: true } }, seen, (c) =>
      c.url === `/api/v2/tenants/${research.id}/members/me` && c.method === 'delete'
        ? { status: 409, data: { code: 'last_owner', params: {}, requestId: '00000000-0000-4000-8000-000000000009' } }
        : undefined)
    renderAt('/')
    await userEvent.click(await screen.findByRole('button', { name: '当前团队：研发部' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: '退出「研发部」' }))
    await userEvent.click(await screen.findByRole('button', { name: '退出团队' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('你是这个团队唯一的管理员')
    expect(assigned).toEqual([])
  })

  it('tells a member that a team without an active owner cannot be left yet', async () => {
    serve({ tenants: [ops], providers: { providers: ['huawei-idaas'], selfServeTeams: true } }, [], (c) =>
      c.url === `/api/v2/tenants/${ops.id}/members/me` && c.method === 'delete'
        ? { status: 409, data: { code: 'last_owner', params: {}, requestId: '00000000-0000-4000-8000-000000000009' } }
        : undefined)
    renderAt('/')
    await userEvent.click(await screen.findByRole('button', { name: '当前团队：运维部' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: '退出「运维部」' }))
    await userEvent.click(await screen.findByRole('button', { name: '退出团队' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('没有能登录的管理员')
    expect(assigned).toEqual([])
  })

  it('treats being removed while leaving as having left', async () => {
    serve({ tenants: [ops, research], providers: { providers: ['email'], selfServeTeams: true } }, [], (c) =>
      c.url === `/api/v2/tenants/${ops.id}/members/me` && c.method === 'delete'
        ? { status: 404, data: { code: 'not_found', params: {}, requestId: '00000000-0000-4000-8000-000000000009' } }
        : undefined)
    renderAt('/')
    await userEvent.click(await screen.findByRole('button', { name: '当前团队：运维部' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: '退出「运维部」' }))
    await userEvent.click(await screen.findByRole('button', { name: '退出团队' }))
    await waitFor(() => expect(assigned).toEqual(['/']))
    expect(rememberedTenant()).toBe(research.id)
  })

  it('keeps the current team when renaming it moves it down the list', async () => {
    const seen: Request[] = []
    const alpha = { id: '00000000-0000-4000-8000-0000000000a1', name: 'alpha', status: 'active', role: 'owner' }
    const beta = { id: '00000000-0000-4000-8000-0000000000b2', name: 'beta', status: 'active', role: 'owner' }
    const state = { tenants: [alpha, beta], providers: { providers: ['email'], selfServeTeams: true } }
    const byName = () => [...state.tenants].sort((a, b) => a.name.localeCompare(b.name))
    fakeBackend((c) => {
      seen.push({ method: c.method, url: c.url, data: c.data })
      if (c.url === '/api/v1/me') return { status: 200, data: demoUser }
      // The server lists memberships by name.
      if (c.url === '/api/v1/me/tenants') return { status: 200, data: { items: byName(), nextCursor: '' } }
      if (c.url === '/auth/providers') return { status: 200, data: state.providers }
      const renamed = c.url?.match(/^\/api\/v2\/tenants\/([0-9a-f-]+)$/)
      if (renamed && c.method === 'patch') {
        const { name } = JSON.parse(String(c.data)) as { name: string }
        state.tenants = state.tenants.map((t) => (t.id === renamed[1] ? { ...t, name } : t))
        return { status: 200, data: { id: renamed[1], name } }
      }
      return undefined
    })
    renderAt('/settings/squads')
    await userEvent.click(await screen.findByRole('button', { name: '成员与邀请' }, { timeout: 5000 }))
    const field = await screen.findByLabelText('名称')
    await waitFor(() => expect(field).toHaveValue('alpha'))
    const section = screen.getByRole('region', { name: '团队名称' })
    for (const name of ['zeta', 'omega']) {
      await userEvent.clear(field)
      await userEvent.type(field, name)
      await userEvent.click(within(section).getByRole('button', { name: '保存' }))
      await waitFor(() => expect(field).toHaveValue(name))
    }
    // Both saves went to the team the page opened on, which stays current and is remembered.
    expect(seen.filter((r) => r.method === 'patch').map((r) => r.url)).toEqual([`/api/v2/tenants/${alpha.id}`, `/api/v2/tenants/${alpha.id}`])
    expect(screen.getByRole('button', { name: '当前团队：omega' })).toBeInTheDocument()
    expect(rememberedTenant()).toBe(alpha.id)
    expect(assigned).toEqual([])
  })

  it('closes members and invitations once the user steps down', async () => {
    const alice = '00000000-0000-4000-8000-000000000002'
    const seen: Request[] = []
    const state = { tenants: [research] as { role: string }[], providers: { providers: ['email'], selfServeTeams: true } }
    const roster = [
      { id: demoUser.id, userId: demoUser.id, tenantId: research.id, displayName: '演示用户', role: 'owner', status: 'active', version: 1 },
      { id: alice, userId: alice, tenantId: research.id, displayName: 'Alice', role: 'owner', status: 'active', version: 1 },
    ]
    serve(state, seen, (c) => {
      if (c.url === `/api/v1/tenants/${research.id}/members`) return { status: 200, data: { items: roster, nextCursor: '' } }
      if (c.url === `/api/v2/tenants/${research.id}/members/${demoUser.id}` && c.method === 'patch') {
        state.tenants = [{ ...research, role: 'member' }]
        roster[0] = { ...roster[0], role: 'member' }
        return { status: 200, data: { userId: demoUser.id, role: 'member' } }
      }
      return undefined
    })
    renderAt('/settings/squads')
    await userEvent.click(await screen.findByRole('button', { name: '成员与邀请' }, { timeout: 5000 }))
    const rosterRegion = await screen.findByRole('region', { name: '工作区成员' })
    const mine = (await within(rosterRegion).findAllByRole('listitem'))[0]
    await waitFor(() => expect(within(mine).getByRole('button', { name: '设为成员' })).toBeEnabled())
    await userEvent.click(within(mine).getByRole('button', { name: '设为成员' }))
    // Stepping down oneself is confirmed first.
    expect(state.tenants[0].role).toBe('owner')
    await userEvent.click(within(mine).getByRole('button', { name: '确认降为成员' }))
    await waitFor(() => expect(screen.queryByRole('region', { name: '工作区成员' })).not.toBeInTheDocument())
    expect(screen.queryByRole('button', { name: '成员与邀请' })).not.toBeInTheDocument()
    const stepDown = seen.filter((r) => r.method === 'patch' && r.url === `/api/v2/tenants/${research.id}/members/${demoUser.id}`)
    expect(stepDown.map((r) => JSON.parse(String(r.data)))).toEqual([{ role: 'member' }])
  })

  it('unmounts the old team\'s pages while reloading, so a draft cannot reach the next team', async () => {
    const seen: Request[] = []
    const state = { tenants: [research, { ...ops, role: 'owner' }] as object[], providers: { providers: ['email'], selfServeTeams: true } }
    serve(state, seen)
    renderAt('/settings/squads')
    await userEvent.click(await screen.findByRole('button', { name: '成员与邀请' }, { timeout: 5000 }))
    const field = await screen.findByLabelText('名称')
    await waitFor(() => expect(field).toHaveValue('研发部'))
    await userEvent.clear(field)
    await userEvent.type(field, '草稿')
    // The user loses 研发部; until the reload lands, nothing of its page may act on 运维部.
    state.tenants = [{ ...ops, role: 'owner' }]
    await client.invalidateQueries()
    await waitFor(() => expect(assigned).toEqual(['/']))
    expect(screen.queryByLabelText('名称')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '保存' })).not.toBeInTheDocument()
    expect(seen.some((r) => r.method === 'patch')).toBe(false)
  })

  it('leaves only once, even if the memberships refetch before the reload lands', async () => {
    const seen: Request[] = []
    const state = { tenants: [ops, research] as object[], providers: { providers: ['email'], selfServeTeams: true } }
    serve(state, seen, (c) => {
      if (c.url?.endsWith('/members/me') && c.method === 'delete') {
        state.tenants = state.tenants.filter((t) => !c.url!.includes((t as { id: string }).id))
        return { status: 204 }
      }
      return undefined
    })
    renderAt('/')
    await userEvent.click(await screen.findByRole('button', { name: '当前团队：运维部' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: '退出「运维部」' }))
    const confirm = await screen.findByRole('button', { name: '退出团队' })
    await userEvent.click(confirm)
    await waitFor(() => expect(assigned).toEqual(['/']))
    // The reload has not landed; a focus refetch drops 运维部 from the list.
    await client.invalidateQueries()
    await waitFor(() => expect(screen.queryByText(/退出「研发部」/)).not.toBeInTheDocument())
    expect(screen.queryByRole('button', { name: '退出团队' })).toBeNull()
    expect(seen.filter((r) => r.method === 'delete').map((r) => r.url)).toEqual([`/api/v2/tenants/${ops.id}/members/me`])
  })

  it('remembers the current team per account', async () => {
    window.localStorage.setItem(tenantStorageKey('00000000-0000-4000-8000-0000000000ff'), ops.id)
    serve({ tenants: [research, ops], providers: { providers: ['email'], selfServeTeams: true } }, [])
    renderAt('/')
    // Another account's last team in this browser is not this one's.
    expect(await screen.findByRole('button', { name: '当前团队：研发部' })).toBeInTheDocument()
    expect(window.localStorage.getItem(tenantStorageKey(demoUser.id))).toBe(research.id)
    expect(window.localStorage.getItem(tenantStorageKey('00000000-0000-4000-8000-0000000000ff'))).toBe(ops.id)
  })

  it('opens one team for every page after another tab signs in as someone else', async () => {
    const other = { ...demoUser, id: '00000000-0000-4000-8000-0000000000ff', displayName: '另一个用户' }
    window.localStorage.setItem(tenantStorageKey(demoUser.id), research.id)
    window.localStorage.setItem(tenantStorageKey(other.id), ops.id)
    const seen: Request[] = []
    const state = { tenants: [research, ops] as object[], providers: { providers: ['email'], selfServeTeams: true }, me: demoUser as object }
    serve(state, seen)
    const router = createMemoryRouter(routes, { initialEntries: ['/'] })
    render(<App client={client} router={router} />)
    expect(await screen.findByRole('button', { name: '当前团队：研发部' })).toBeInTheDocument()
    // The shared cookie now belongs to another account, which last had 运维部 open.
    state.me = other
    // What the session gate does on the other tab's `storage` event.
    await client.resetQueries()
    expect(await screen.findByRole('button', { name: '当前团队：运维部' })).toBeInTheDocument()
    const from = seen.length
    await router.navigate('/settings/squads')
    // The page mounted after the switch reads the same team the rail shows.
    const teams = () => seen.slice(from).flatMap((r) => [research.id, ops.id].filter((id) => r.url?.includes(id)))
    await waitFor(() => expect(teams().length).toBeGreaterThan(0))
    expect(new Set(teams())).toEqual(new Set([ops.id]))
    expect(screen.getByRole('button', { name: '当前团队：运维部' })).toBeInTheDocument()
  })

  it('reloads into the next team when the current one is lost', async () => {
    const state = { tenants: [research, ops] as object[], providers: { providers: ['email'], selfServeTeams: true } }
    serve(state, [])
    renderAt('/')
    expect(await screen.findByRole('button', { name: '当前团队：研发部' })).toBeInTheDocument()
    // An owner removed the user; the next refetch of the memberships no longer lists the team.
    state.tenants = [ops]
    await client.invalidateQueries()
    await waitFor(() => expect(assigned).toEqual(['/']))
    expect(rememberedTenant()).toBe(ops.id)
  })

  it('keeps the create dialog open until the team is created', async () => {
    let answer: (reply: { status: number; data?: unknown }) => void = () => {}
    serve({ tenants: [research], providers: { providers: ['email'], selfServeTeams: true } }, [], (c) =>
      c.url === '/api/v2/tenants' && c.method === 'post' ? new Promise((resolve) => { answer = resolve }) as never : undefined)
    renderAt('/')
    await userEvent.click(await screen.findByRole('button', { name: '当前团队：研发部' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: '新建团队' }))
    await userEvent.type(await screen.findByLabelText('团队名称'), '运维部')
    await userEvent.click(screen.getByRole('button', { name: '创建团队' }))
    expect(await screen.findByRole('button', { name: '正在创建…' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '取消' })).toBeDisabled()
    await userEvent.keyboard('{Escape}')
    expect(screen.getByLabelText('团队名称')).toBeInTheDocument()
    answer({ status: 201, data: { tenant: { ...ops, role: 'owner' } } })
    await waitFor(() => expect(assigned).toEqual(['/']))
  })

  it('retries an unanswered creation with the same name and key, and a refused one with a new key', async () => {
    const posts: Request[] = []
    const replies = [
      { status: 400, data: { code: 'invalid_name', params: {}, requestId: '00000000-0000-4000-8000-000000000009' } },
      { status: 503, data: { code: 'unavailable', params: {}, requestId: '00000000-0000-4000-8000-000000000009' } },
      { status: 201, data: { tenant: { ...research } } },
    ]
    serve({ tenants: [], providers: { providers: ['huawei-idaas'], selfServeTeams: true } }, posts, (c) =>
      c.url === '/api/v2/tenants' && c.method === 'post' ? replies.shift() : undefined)
    renderAt('/')
    const field = await screen.findByLabelText('团队名称')
    await userEvent.type(field, '研发')
    await userEvent.click(screen.getByRole('button', { name: '创建团队' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('团队名称不能为空')
    await userEvent.type(field, '部')
    await userEvent.click(screen.getByRole('button', { name: '创建团队' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('团队可能已经建好')
    expect(field).toBeDisabled()
    await userEvent.click(screen.getByRole('button', { name: '重试' }))
    await waitFor(() => expect(assigned).toEqual(['/']))
    const sent = posts.filter((r) => r.url === '/api/v2/tenants').map((r) => ({ name: JSON.parse(String(r.data)).name, key: r.headers?.['Idempotency-Key'] }))
    expect(sent.map((r) => r.name)).toEqual(['研发', '研发部', '研发部'])
    expect(sent[1].key).not.toBe(sent[0].key)
    expect(sent[2].key).toBe(sent[1].key)
    // A request that never answers gives up after 30 s and counts as unknown.
    expect(posts.filter((r) => r.url === '/api/v2/tenants').every((r) => r.timeout === 30_000)).toBe(true)
  })

  it('keeps the name and key for a retry when creation times out', async () => {
    const posts: Request[] = []
    let timedOut = false
    serve({ tenants: [], providers: { providers: ['huawei-idaas'], selfServeTeams: true } }, posts, (c) => {
      if (c.url !== '/api/v2/tenants' || c.method !== 'post') return undefined
      if (timedOut) return { status: 201, data: { tenant: { ...research } } }
      timedOut = true
      // What axios raises once `timeout` passes: no response at all.
      throw new AxiosError('timeout of 30000ms exceeded', 'ECONNABORTED', c as InternalAxiosRequestConfig)
    })
    renderAt('/')
    const field = await screen.findByLabelText('团队名称')
    await userEvent.type(field, '研发部')
    await userEvent.click(screen.getByRole('button', { name: '创建团队' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('团队可能已经建好')
    expect(field).toBeDisabled()
    expect(field).toHaveValue('研发部')
    await userEvent.click(screen.getByRole('button', { name: '重试' }))
    await waitFor(() => expect(assigned).toEqual(['/']))
    const sent = posts.filter((r) => r.url === '/api/v2/tenants')
    expect(sent.map((r) => JSON.parse(String(r.data)).name)).toEqual(['研发部', '研发部'])
    expect(sent[1].headers?.['Idempotency-Key']).toBe(sent[0].headers?.['Idempotency-Key'])
  })

  it('lets a member take over through an owner link after confirming', async () => {
    let accepted = false
    serve({ tenants: [ops], providers: { providers: ['huawei-idaas'], selfServeTeams: true } }, [], (c) => {
      if (c.url === '/api/v1/invites/preview') {
        return { status: 200, data: { state: 'active', tenant: { id: ops.id, name: ops.name }, squad: null, role: 'owner', alreadyMember: true, canTakeOver: !accepted } }
      }
      if (c.url === '/api/v1/invites/accept') return (accepted = true), { status: 200, data: { tenantId: ops.id } }
      return undefined
    })
    renderAt('/invite/owner-token')
    expect(await screen.findByText(/这是一条管理员链接/)).toBeInTheDocument()
    expect(accepted).toBe(false)
    await userEvent.click(screen.getByRole('button', { name: '接任管理员' }))
    await waitFor(() => expect(accepted).toBe(true))
    expect(rememberedTenant()).toBe(ops.id)
  })
})
