import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Check, LogOut, Plus } from 'lucide-react'
import { AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { leaveTeam } from '@/features/settings/api/generated'
import { codeOf, statusOf } from '@/lib/api-client'
import { useSelfServeTeams } from '@/lib/deploy-mode'
import { navigation, rememberTenant, switchTenant, useMyTenants } from '@/app/auth/current-tenant'
import { CreateTeamForm } from './create-team-form'

/**
 * The current team at the top of the icon rail. Its menu lists every team the user belongs to,
 * creates a new one when the server allows it, and leaves the current one. Switching reloads the app
 * into the chosen team, so no page keeps state from the previous one.
 */
export function TeamSwitcher() {
  const tenants = useMyTenants()
  const selfServe = useSelfServeTeams()
  const [creating, setCreating] = useState(false)
  const [creatingBusy, setCreatingBusy] = useState(false)
  const [leaving, setLeaving] = useState(false)
  const items = tenants.data?.items ?? []
  const current = items[0]
  const leave = useMutation({
    mutationFn: async () => {
      try {
        await leaveTeam(current!.id)
      } catch (e) {
        // 404: an owner removed the caller meanwhile, so they are out either way.
        if (statusOf(e) !== 404) throw e
      }
    },
    onSuccess: () => {
      // The next team, if any, opens; with none left the shell shows the no-team screen.
      rememberTenant(items[1]?.id ?? '')
      navigation.assign('/')
    },
  })
  if (!current) return null

  return <>
    <DropdownMenu>
      <DropdownMenuTrigger render={
        <button type="button" aria-label={`当前团队：${current.name}`} title={current.name}
          className="mb-2.5 flex size-8 items-center justify-center rounded-lg bg-brand-soft text-xs font-semibold text-brand ring-1 ring-brand/15 outline-none focus-visible:ring-3 focus-visible:ring-ring/50" />
      }>
        {current.name.slice(0, 1)}
      </DropdownMenuTrigger>
      <DropdownMenuContent side="right" align="start" className="w-60">
        <DropdownMenuGroup>
          <DropdownMenuLabel>团队</DropdownMenuLabel>
          {items.map((t) => (
            <DropdownMenuItem key={t.id} onClick={() => { if (t.id !== current.id) switchTenant(t.id) }}>
              <Check className={t.id === current.id ? 'opacity-100' : 'opacity-0'} />
              <span className="min-w-0 flex-1 truncate">{t.name}</span>
              <span className="text-xs text-muted-foreground">{t.role === 'owner' ? '管理员' : '成员'}</span>
            </DropdownMenuItem>
          ))}
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        {selfServe && <DropdownMenuItem onClick={() => setCreating(true)}><Plus />新建团队</DropdownMenuItem>}
        <DropdownMenuItem onClick={() => { leave.reset(); setLeaving(true) }}><LogOut />退出「{current.name}」</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>

    <Dialog open={creating} onOpenChange={(open) => { if (!creatingBusy) setCreating(open) }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>新建团队</DialogTitle>
          <DialogDescription>团队之间的项目、任务和成员互相独立。</DialogDescription>
        </DialogHeader>
        <CreateTeamForm onCancel={() => setCreating(false)} onBusyChange={setCreatingBusy} />
      </DialogContent>
    </Dialog>

    <AlertDialog open={leaving} onOpenChange={(open) => { if (!leave.isPending && !leave.isSuccess) setLeaving(open) }}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>退出「{current.name}」？</AlertDialogTitle>
          <AlertDialogDescription>退出后你看不到这个团队，你在里面的记录保留。要重新加入，请联系团队管理员邀请你。</AlertDialogDescription>
        </AlertDialogHeader>
        {leave.isError && <p role="alert" className="text-sm text-destructive">
          {codeOf(leave.error) !== 'last_owner'
            ? '退出失败，请重试。'
            : current.role === 'owner'
              ? '你是这个团队唯一的管理员，请先在「设置 → 小队 → 成员与邀请」把别人设为管理员。'
              // The team has no owner who can sign in; members stay until the deployer recovers one.
              : '这个团队目前没有能登录的管理员，暂时不能退出。请联系部署方用 admin-invite 找回管理员后再试。'}
        </p>}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={leave.isPending}>取消</AlertDialogCancel>
          <Button variant="destructive" disabled={leave.isPending || leave.isSuccess} onClick={() => leave.mutate()}>退出团队</Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  </>
}
