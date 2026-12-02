import { useEffect, useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { createTeam } from '@/features/settings/api/generated'
import { codeOf, statusOf } from '@/lib/api-client'
import { switchTenant } from '@/app/auth/current-tenant'

const MAX_NAME = 64

/**
 * Creates a team the signed-in user will own, then opens it. Names are display only and may repeat.
 * One idempotency key per attempt keeps a double submit or a retried request to a single team.
 *
 * When a request's outcome is unknown (no answer, or a server error), the team may already exist,
 * so the retry sends the same name with the same key and the name is locked until it answers; a
 * clear refusal (an invalid name, creation turned off) created nothing, so the name can be edited
 * and the next attempt gets a new key.
 */
export function CreateTeamForm({ onCancel, onBusyChange }: { onCancel?: () => void; onBusyChange?: (busy: boolean) => void }) {
  const [name, setName] = useState('')
  const [key, setKey] = useState(() => crypto.randomUUID())
  const [unsure, setUnsure] = useState(false)
  const create = useMutation({
    // A request that never answers would hold the dialog open; after 30 s it counts as unknown.
    mutationFn: () => createTeam({ name: name.trim() }, { headers: { 'Idempotency-Key': key }, timeout: 30_000 }),
    onSuccess: (created) => switchTenant(created.tenant.id),
    onError: (e) => {
      const status = statusOf(e)
      const known = status !== undefined && status < 500
      setUnsure(!known)
      if (known) setKey(crypto.randomUUID())
    },
  })
  // Leaving the dialog mid-request would let its success yank the user into the new team later.
  const busy = create.isPending || create.isSuccess
  useEffect(() => onBusyChange?.(busy), [busy, onBusyChange])
  const trimmed = name.trim()
  return <form className="flex flex-col gap-3" aria-label="新建团队" onSubmit={(e) => { e.preventDefault(); if (trimmed && !busy) create.mutate() }}>
    <div className="flex flex-col gap-1.5">
      <Label htmlFor="create-team-name">团队名称</Label>
      <Input id="create-team-name" autoFocus maxLength={MAX_NAME} value={name} placeholder="例如：研发部"
        disabled={busy || unsure} onChange={(e) => setName(e.target.value)} />
      <p className="text-xs text-muted-foreground">你会成为这个团队的管理员，之后可以生成邀请链接拉其他人加入。</p>
    </div>
    {create.isError && <p role="alert" className="text-sm text-destructive">
      {unsure ? '没有收到结果，团队可能已经建好。请用同样的名称重试，不会重复创建。' : messageFor(codeOf(create.error))}
    </p>}
    <div className="flex gap-2">
      <Button type="submit" disabled={!trimmed || busy}>{create.isPending ? '正在创建…' : unsure ? '重试' : '创建团队'}</Button>
      {onCancel && <Button type="button" variant="ghost" disabled={busy} onClick={onCancel}>取消</Button>}
    </div>
  </form>
}

function messageFor(code: string | undefined) {
  switch (code) {
    case 'self_serve_teams_disabled': return '这个部署没有开放自助建团队，请联系管理员要邀请链接。'
    case 'invalid_name': return `团队名称不能为空，最多 ${MAX_NAME} 个字。`
    default: return '创建失败，请重试。'
  }
}
