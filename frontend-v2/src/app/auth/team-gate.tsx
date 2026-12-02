import { useEffect, useState, type ReactNode } from 'react'
import { OraMark } from '@/components/ora-mark'
import { useEmailLogin, useSelfServeTeams } from '@/lib/deploy-mode'
import { CreateTeamForm } from '@/app/teams/create-team-form'
import { navigation, useMyTenants } from './current-tenant'
import { SignOutButton } from './sign-out-button'

/**
 * Signing in does not join a team (A6 D4): an account nobody invited belongs to no workspace, and
 * every page below needs one. Such an account sees this screen instead of an empty shell. Where the
 * server allows it, the screen creates a team the user will own (self-serve teams D5); otherwise, or
 * besides, it says how to be let in: an invitation link on a deployment, an email invitation where
 * the email login runs (which has no member links). While the memberships load, or if they fail, the
 * shell renders as before and its pages report their own state.
 *
 * The current team is fixed for the page load (see pinCurrent). If the user loses it while the app
 * is open, for instance an owner removes them, the app reloads into the next team so no page keeps
 * the old team's state.
 */
export function TeamGate({ children }: { children: ReactNode }) {
  const tenants = useMyTenants()
  const selfServe = useSelfServeTeams()
  const emailLogin = useEmailLogin()
  const current = tenants.data?.items[0]?.id
  // The first team this page load shows. Once it changes the app reloads, and the old team's pages
  // must not stay mounted meanwhile: a draft or a dialog there would now act on the new team.
  const [shown, setShown] = useState<string>()
  if (current && !shown) setShown(current)
  const switching = !!current && !!shown && shown !== current
  useEffect(() => {
    if (switching) navigation.assign('/')
  }, [switching])
  if (switching) return null
  if (tenants.data && tenants.data.items.length === 0) {
    const join = emailLogin
      ? '要加入已有团队，请联系团队管理员按邮箱邀请你。'
      : '要加入已有团队，请联系团队管理员要一个邀请链接，打开链接即可加入。'
    return <div className="flex h-svh items-center justify-center bg-sidebar px-4">
      <div className="flex w-full max-w-sm flex-col gap-4 rounded-2xl border bg-card p-8 text-sm">
        <OraMark className="size-10" />
        <h1 className="text-xl font-semibold tracking-tight">还没有加入团队</h1>
        {selfServe && <CreateTeamForm />}
        <p className="text-muted-foreground">{join}</p>
        <SignOutButton />
      </div>
    </div>
  }
  return children
}
