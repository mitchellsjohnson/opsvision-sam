import * as Dialog from '@radix-ui/react-dialog'
import clsx from 'clsx'
import { Lock } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { useLockPeriod, useMe, useUnlockPeriod, type PeriodLock } from '../../api/queries'
import { FormError, TextAreaField, primaryButton, secondaryButton } from '../admin/formUi'

const MAX_REASON_LENGTH = 280

const dialogClass =
  'fixed left-1/2 top-1/2 z-50 max-h-[90vh] w-[min(94vw,28rem)] -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-lg bg-white p-6 shadow-xl'

export interface PeriodLockProps {
  scorecardId: string
  /** The month, e.g. `2026-M10`. */
  period: string
  /** Human label for the month, e.g. `Oct 2026`. */
  periodLabel: string
  /** The month's lock: `null` when it is open, `undefined` while it loads. */
  lock: PeriodLock | null | undefined
}

/** What a locked month means for the reader, with its reason when one was given. */
function lockSentence(lock: PeriodLock, isAdmin: boolean, periodLabel: string, forAdmin: string) {
  const text = `${periodLabel} is locked. ${isAdmin ? forAdmin : 'Only an admin can change its values.'}`
  const reason = lock.reason.trim()
  return reason === '' ? text : `${text} Reason: ${reason}`
}

/**
 * The month's lock on Enter data. Its status node stays mounted, even while the month
 * loads, so a lock or unlock made while the page is open is announced. Empty, it takes
 * no layout space.
 */
export function EntryLockStatus({ scorecardId, period, periodLabel, lock }: PeriodLockProps) {
  const me = useMe()
  const month = `${scorecardId}|${period}`
  const [lockedMonth, setLockedMonth] = useState('')
  if (lock && lockedMonth !== month) setLockedMonth(month)

  let text = ''
  if (lock !== undefined && me.data !== undefined) {
    if (lock) {
      text = lockSentence(lock, me.data.role === 'admin', periodLabel, 'Changes you save are recorded as revisions.')
    } else if (lockedMonth === month) {
      text = `${periodLabel} is unlocked.`
    }
  }

  return (
    <p
      role="status"
      className={
        text === '' ? 'sr-only' : 'flex items-start gap-1.5 rounded-md border border-status-y bg-status-y-bg p-3 text-sm'
      }
    >
      {text !== '' && lock && <Lock aria-hidden="true" className="mt-0.5 size-4 shrink-0" />}
      {text !== '' && <span>{text}</span>}
    </p>
  )
}

/**
 * The month's lock on the report, for every viewer. Admins are also told when the month
 * is open. Renders nothing while the locks load.
 */
export function ReportLockStatus({ periodLabel, lock, id }: PeriodLockProps & { id?: string }) {
  const me = useMe()
  if (lock === undefined || me.data === undefined) return null
  const isAdmin = me.data.role === 'admin'
  if (!lock && !isAdmin) return null
  return (
    <span id={id} role="status" className="rounded-md border border-amber bg-cream px-2 py-1 text-sm">
      {lock
        ? lockSentence(lock, isAdmin, periodLabel, 'Data changes are recorded as revisions.')
        : 'This month is not locked.'}
    </span>
  )
}

type Direction = 'lock' | 'unlock'

const DIRECTIONS: Record<Direction, { title: string; description: string; label: string; pendingLabel: string }> = {
  lock: {
    title: 'Lock',
    description:
      'Contributors can no longer change its data. Admins still can, and each change is recorded as a revision.',
    label: 'Lock month',
    pendingLabel: 'Locking…',
  },
  unlock: {
    title: 'Unlock',
    description: 'Contributors can change its data again.',
    label: 'Unlock month',
    pendingLabel: 'Unlocking…',
  },
}

/** Lock month or Unlock month, each behind a confirmation. Admins only; renders nothing for others. */
export function PeriodLockControl(props: PeriodLockProps) {
  return <PeriodLockDialog key={`${props.scorecardId}|${props.period}`} {...props} />
}

function PeriodLockDialog({ scorecardId, period, periodLabel, lock }: PeriodLockProps) {
  const me = useMe()
  const lockMonth = useLockPeriod(scorecardId)
  const unlockMonth = useUnlockPeriod(scorecardId)
  // The direction is fixed when the dialog opens: the lock can change under an open
  // dialog while its own mutation refreshes the page, and must not turn Lock into Unlock.
  // A different month remounts this component, closing the dialog.
  const [open, setOpen] = useState<Direction | null>(null)
  const [reason, setReason] = useState('')
  if (me.data?.role !== 'admin' || lock === undefined) return null

  const pending = lockMonth.isPending || unlockMonth.isPending
  const direction = open ?? (lock ? 'unlock' : 'lock')
  const text = DIRECTIONS[direction]
  const error = (direction === 'lock' ? lockMonth : unlockMonth).error
  const errors = error ? [`Nothing was changed. ${error.message}`] : []

  function onOpenChange(next: boolean) {
    if (pending) return
    setOpen(next ? direction : null)
    if (next) {
      setReason('')
      lockMonth.reset()
      unlockMonth.reset()
    }
  }

  function confirm(e: FormEvent) {
    e.preventDefault()
    if (pending) return
    const done = { onSuccess: () => setOpen(null) }
    if (direction === 'unlock') unlockMonth.mutate(period, done)
    else lockMonth.mutate({ period, reason: reason.trim() }, done)
  }

  return (
    <Dialog.Root open={open !== null} onOpenChange={onOpenChange}>
      <Dialog.Trigger asChild>
        <button type="button" aria-haspopup="dialog" className={clsx(secondaryButton, 'inline-flex items-center gap-1.5')}>
          <Lock aria-hidden="true" className="size-4" />
          {DIRECTIONS[lock ? 'unlock' : 'lock'].label}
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
            {`${text.title} ${periodLabel}?`}
          </Dialog.Title>
          <Dialog.Description className="mt-1 text-sm text-ink/80">{text.description}</Dialog.Description>
          <form onSubmit={confirm} className="mt-4 space-y-4">
            <FormError messages={errors} />
            {direction === 'lock' && (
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
                {pending ? text.pendingLabel : text.label}
              </button>
            </div>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
