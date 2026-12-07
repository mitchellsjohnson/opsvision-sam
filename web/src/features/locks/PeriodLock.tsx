import * as Dialog from '@radix-ui/react-dialog'
import clsx from 'clsx'
import { Lock } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { useLockPeriod, useMe, usePeriodLock, useUnlockPeriod } from '../../api/queries'
import { FormError, TextAreaField, primaryButton, secondaryButton } from '../admin/formUi'

/** The same cap the API puts on a lock's reason. */
const MAX_REASON_LENGTH = 280

const dialogClass =
  'fixed left-1/2 top-1/2 z-50 max-h-[90vh] w-[min(94vw,28rem)] -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-lg bg-white p-6 shadow-xl'

export interface PeriodLockProps {
  scorecardId: string
  /** The month, e.g. `2026-M10`. */
  period: string
  /** Human label for the month, e.g. `Oct 2026`. */
  periodLabel: string
}

export interface PeriodLockNoticeProps extends PeriodLockProps {
  /** Report shows the state inline in its toolbar, and tells admins when the month is open. */
  where: 'entry' | 'report'
  /** For a caller's aria-describedby (Report's Publish button). */
  id?: string
}

/** What the month's lock means for the person reading it. Renders nothing while the locks load. */
export function PeriodLockNotice({ scorecardId, period, periodLabel, where, id }: PeriodLockNoticeProps) {
  const me = useMe()
  const lock = usePeriodLock(scorecardId, period)
  const isAdmin = me.data?.role === 'admin'
  if (lock === undefined || !me.data) return null
  const inline = where === 'report'
  const className = inline
    ? 'rounded-md border border-amber bg-cream px-2 py-1 text-sm'
    : 'flex items-start gap-1.5 rounded-md border border-status-y bg-status-y-bg p-3 text-sm'

  if (lock === null) {
    if (!inline || !isAdmin) return null
    return (
      <span id={id} role="status" className={className}>
        This month is not locked.
      </span>
    )
  }

  const text = isAdmin
    ? inline
      ? `${periodLabel} is locked. Data changes are recorded as revisions.`
      : `${periodLabel} is locked. Changes you save are recorded as revisions.`
    : `${periodLabel} is locked. Only an admin can change its values.`
  const reason = lock.reason.trim()
  const Tag = inline ? 'span' : 'p'
  return (
    <Tag id={id} role="status" className={className}>
      {!inline && <Lock aria-hidden="true" className="mt-0.5 size-4 shrink-0" />}
      <span>
        {text}
        {reason !== '' && ` Reason: ${reason}`}
      </span>
    </Tag>
  )
}

/** Lock month or Unlock month, each behind a confirmation. Admins only; renders nothing for others. */
export function PeriodLockControl({ scorecardId, period, periodLabel }: PeriodLockProps) {
  const me = useMe()
  const lock = usePeriodLock(scorecardId, period)
  const lockMonth = useLockPeriod(scorecardId)
  const unlockMonth = useUnlockPeriod(scorecardId)
  const [open, setOpen] = useState(false)
  const [reason, setReason] = useState('')
  if (me.data?.role !== 'admin' || lock === undefined) return null

  const locked = lock !== null
  const action = locked ? unlockMonth : lockMonth
  const pending = action.isPending
  const errors = action.error ? [`Nothing was changed. ${action.error.message}`] : []

  function onOpenChange(next: boolean) {
    if (pending) return
    setOpen(next)
    if (next) {
      setReason('')
      lockMonth.reset()
      unlockMonth.reset()
    }
  }

  function confirm(e: FormEvent) {
    e.preventDefault()
    const done = { onSuccess: () => setOpen(false) }
    if (locked) unlockMonth.mutate(period, done)
    else lockMonth.mutate({ period, reason: reason.trim() }, done)
  }

  const label = locked ? 'Unlock month' : 'Lock month'
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Trigger asChild>
        <button type="button" aria-haspopup="dialog" className={clsx(secondaryButton, 'inline-flex items-center gap-1.5')}>
          <Lock aria-hidden="true" className="size-4" />
          {label}
        </button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-ink/40" />
        <Dialog.Content
          role="alertdialog"
          className={dialogClass}
          onEscapeKeyDown={(e) => pending && e.preventDefault()}
          onPointerDownOutside={(e) => pending && e.preventDefault()}
        >
          <Dialog.Title className="text-lg font-semibold text-accent-deep">
            {locked ? `Unlock ${periodLabel}?` : `Lock ${periodLabel}?`}
          </Dialog.Title>
          <Dialog.Description className="mt-1 text-sm text-ink/80">
            {locked
              ? 'Contributors can change its data again.'
              : 'Contributors can no longer change its data. Admins still can, and each change is recorded as a revision.'}
          </Dialog.Description>
          <form onSubmit={confirm} className="mt-4 space-y-4">
            <FormError messages={errors} />
            {!locked && (
              <TextAreaField
                label="Reason (optional)"
                hint="Shown to everyone who opens this month."
                rows={2}
                maxLength={MAX_REASON_LENGTH}
                value={reason}
                onChange={(e) => setReason(e.target.value)}
              />
            )}
            <div className="flex flex-wrap justify-end gap-2">
              <button type="button" className={secondaryButton} disabled={pending} onClick={() => onOpenChange(false)}>
                Cancel
              </button>
              <button type="submit" className={primaryButton} disabled={pending}>
                {pending ? (locked ? 'Unlocking…' : 'Locking…') : label}
              </button>
            </div>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
