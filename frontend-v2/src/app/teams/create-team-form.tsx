import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { createTeam } from '@/features/settings/api/generated'
import { codeOf } from '@/lib/api-client'
import { switchTenant } from '@/app/auth/current-tenant'

const MAX_NAME = 64

/**
 * Creates a team the signed-in user will own, then opens it. Names are display only and may repeat.
 * One idempotency key per form keeps a double submit or a retried request to a single team.
 */
export function CreateTeamForm({ onCancel }: { onCancel?: () => void }) {
  const [name, setName] = useState('')
  const [key] = useState(() => crypto.randomUUID())
  const create = useMutation({
    mutationFn: () => createTeam({ name: name.trim() }, { headers: { 'Idempotency-Key': key } }),
    onSuccess: (created) => switchTenant(created.tenant.id),
  })
  const trimmed = name.trim()
  return <form className="flex flex-col gap-3" aria-label="新建团队" onSubmit={(e) => { e.preventDefault(); if (trimmed) create.mutate() }}>
    <div className="flex flex-col gap-1.5">
      <Label htmlFor="create-team-name">团队名称</Label>
      <Input id="create-team-name" autoFocus maxLength={MAX_NAME} value={name} placeholder="例如：研发部"
        disabled={create.isPending || create.isSuccess} onChange={(e) => setName(e.target.value)} />
      <p className="text-xs text-muted-foreground">你会成为这个团队的管理员，之后可以生成邀请链接拉其他人加入。</p>
    </div>
    {create.isError && <p role="alert" className="text-sm text-destructive">{messageFor(codeOf(create.error))}</p>}
    <div className="flex gap-2">
      <Button type="submit" disabled={!trimmed || create.isPending || create.isSuccess}>创建团队</Button>
      {onCancel && <Button type="button" variant="ghost" onClick={onCancel}>取消</Button>}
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
