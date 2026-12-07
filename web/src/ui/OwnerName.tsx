import type { OwnerRef } from '../api/queries'

export function ownerLabel(owner: OwnerRef | undefined): string {
  if (!owner) return 'Unassigned'
  return owner.state === 'former' ? 'Former member' : owner.name
}

export function OwnerName({ owner }: { owner: OwnerRef | undefined }) {
  if (owner && owner.state !== 'former') return <>{owner.name}</>
  return <span className={owner ? 'italic text-ink/80' : 'text-ink/80'}>{ownerLabel(owner)}</span>
}
