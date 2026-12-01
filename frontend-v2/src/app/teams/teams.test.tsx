import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createMemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { demoUser, fakeBackend } from '@/test/backend'
import { App } from '../app'
import { navigation, rememberedTenant } from '../auth/current-tenant'
import { routes } from '../routes'

const renderAt = (path: string) => render(<App router={createMemoryRouter(routes, { initialEntries: [path] })} />)

const research = { id: '00000000-0000-4000-8000-0000000000aa', name: '研发部', status: 'active', role: 'owner' }
const ops = { id: '00000000-0000-4000-8000-0000000000bb', name: '运维部', status: 'active', role: 'member' }

type Request = { method?: string; url?: string; data?: unknown; headers?: Record<string, unknown> }

function serve(state: { tenants: object[]; providers: object }, seen: Request[], extra: (c: Request) => { status: number; data?: unknown } | undefined = () => undefined) {
  fakeBackend((c) => {
    seen.push({ method: c.method, url: c.url, data: c.data, headers: { ...c.headers } })
    if (c.url === '/api/v1/me') return { status: 200, data: demoUser }
    if (c.url === '/api/v1/me/tenants') return { status: 200, data: { items: state.tenants, nextCursor: '' } }
    if (c.url === '/auth/providers') return { status: 200, data: state.providers }
    return extra(c)
  })
}

describe('self-serve teams', () => {
  let assigned: string[]
  beforeEach(() => {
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
    window.localStorage.setItem('ora.currentTenant', ops.id)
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
