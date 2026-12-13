import clsx from 'clsx'
import { useId, useState, type FormEvent } from 'react'
import { ApiError } from '../../api/errors'
import {
  useAddComment,
  useCommentThreads,
  useCreateCommentThread,
  useUpdateCommentThread,
  type CommentMember,
  type CommentTarget,
  type CommentThread,
} from '../../api/queries'
import { inputClass, primaryButton, secondaryButton } from '../admin/formUi'
import { mentionedIds, withMention } from './mentions'

function errorText(error: unknown): string {
  if (error instanceof ApiError) {
    return [error.message, ...error.details.map((d) => d.message)].join(' ')
  }
  return error instanceof Error ? error.message : 'Something went wrong.'
}

function when(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
}

interface ComposerProps {
  label: string
  submitLabel: string
  mentionable: readonly CommentMember[]
  pending: boolean
  error: unknown
  /** Resolves when saved; the composer clears. */
  onSubmit: (text: string, mentions: string[]) => Promise<unknown>
}

/** A plain-text box with a picker that inserts "@Name" for a member who can read the target. */
function Composer({ label, submitLabel, mentionable, pending, error, onSubmit }: ComposerProps) {
  const id = useId()
  const [text, setText] = useState('')
  const [picked, setPicked] = useState<CommentMember[]>([])
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (text.trim() === '') return
    try {
      await onSubmit(text.trim(), mentionedIds(text, picked))
      setText('')
      setPicked([])
    } catch {
      // The error shows below; the draft stays.
    }
  }
  return (
    <form onSubmit={submit} className="mt-2 space-y-2">
      <label htmlFor={id} className="block text-sm font-medium">
        {label}
      </label>
      <textarea
        id={id}
        className={inputClass}
        rows={2}
        maxLength={1000}
        value={text}
        onChange={(e) => setText(e.target.value)}
      />
      <div className="flex flex-wrap items-center gap-2">
        <select
          aria-label={`Mention a member (${label})`}
          className="rounded-md border border-ink/40 bg-white px-2 py-1.5 text-sm"
          value=""
          onChange={(e) => {
            const m = mentionable.find((x) => x.userId === e.target.value)
            if (!m) return
            setText((t) => withMention(t, m))
            setPicked((p) => [...p, m])
          }}
        >
          <option value="">@ Mention…</option>
          {mentionable.map((m) => (
            <option key={m.userId} value={m.userId}>
              {m.name}
            </option>
          ))}
        </select>
        <button type="submit" className={primaryButton} disabled={pending || text.trim() === ''}>
          {submitLabel}
        </button>
      </div>
      {error != null && (
        <p role="alert" className="text-sm font-medium text-status-r break-words">
          {errorText(error)}
        </p>
      )}
    </form>
  )
}

function Thread({
  scorecardId,
  target,
  thread,
  mentionable,
}: {
  scorecardId: string
  target: CommentTarget
  thread: CommentThread
  mentionable: readonly CommentMember[]
}) {
  const add = useAddComment(scorecardId, target)
  const update = useUpdateCommentThread(scorecardId, target)
  const [assignee, setAssignee] = useState(thread.assignee?.userId ?? '')
  const [due, setDue] = useState(thread.dueDate ?? '')
  const first = thread.comments[0]
  const heading = `Thread by ${first?.authorName ?? 'a member'}`
  return (
    <li className={clsx('rounded-lg border p-3', thread.resolved ? 'border-ink/10 bg-cream/50' : 'border-ink/20 bg-white')}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs font-medium text-ink/70">
          {heading}
          {thread.resolved && ` · Resolved${thread.resolvedBy ? ` by ${thread.resolvedBy.name}` : ''}`}
        </p>
        <button
          type="button"
          className={clsx(secondaryButton, 'min-h-8')}
          disabled={update.isPending}
          onClick={() => update.mutate({ id: thread.id, body: { resolved: !thread.resolved } })}
        >
          {thread.resolved ? 'Reopen' : 'Resolve'}
        </button>
      </div>
      <ol className="mt-2 space-y-2">
        {thread.comments.map((c) => (
          <li key={c.id} className="text-sm">
            <p>
              <span className="font-medium">{c.authorName}</span>{' '}
              <time className="text-xs text-ink/70" dateTime={c.createdAt}>
                {when(c.createdAt)}
              </time>
            </p>
            {/* Plain text only: React escapes it, and line breaks are kept by CSS. */}
            <p className="whitespace-pre-wrap break-words">{c.text}</p>
          </li>
        ))}
      </ol>
      <p className="mt-2 text-sm">
        {thread.assignee ? (
          <>
            Assigned to <span className="font-medium">{thread.assignee.name}</span>
            {thread.dueDate ? ` · due ${thread.dueDate}` : ''}
          </>
        ) : (
          <span className="text-ink/70">Not assigned</span>
        )}
      </p>
      <div className="mt-1 flex flex-wrap items-end gap-2">
        <label className="text-xs font-medium">
          Assignee
          <select
            className="mt-1 block rounded-md border border-ink/40 bg-white px-2 py-1.5 text-sm"
            value={assignee}
            onChange={(e) => setAssignee(e.target.value)}
          >
            <option value="">Nobody</option>
            {mentionable.map((m) => (
              <option key={m.userId} value={m.userId}>
                {m.name}
              </option>
            ))}
          </select>
        </label>
        <label className="text-xs font-medium">
          Due date
          <input
            type="date"
            className="mt-1 block rounded-md border border-ink/40 bg-white px-2 py-1.5 text-sm"
            value={due}
            disabled={assignee === ''}
            onChange={(e) => setDue(e.target.value)}
          />
        </label>
        <button
          type="button"
          className={clsx(secondaryButton, 'min-h-8')}
          disabled={update.isPending}
          onClick={() =>
            update.mutate({
              id: thread.id,
              body: assignee === '' ? { unassign: true } : { assign: { assigneeId: assignee, ...(due ? { dueDate: due } : {}) } },
            })
          }
        >
          Save assignment
        </button>
      </div>
      {update.isError && (
        <p role="alert" className="mt-1 text-sm font-medium text-status-r break-words">
          {errorText(update.error)}
        </p>
      )}
      <Composer
        label="Reply"
        submitLabel="Reply"
        mentionable={mentionable}
        pending={add.isPending}
        error={add.error}
        onSubmit={(text, mentions) => add.mutateAsync({ id: thread.id, text, mentions })}
      />
    </li>
  )
}

export interface CommentsPanelProps {
  scorecardId: string
  target: CommentTarget
  /** Heading level text, e.g. "Discussion". */
  title?: string
  headingClassName?: string
}

/** Live discussion on one target. Legacy workbook notes are shown elsewhere and are not part of it. */
export function CommentsPanel({
  scorecardId,
  target,
  title = 'Discussion',
  headingClassName = 'text-lg font-semibold text-accent-deep',
}: CommentsPanelProps) {
  const headingId = useId()
  const threads = useCommentThreads(scorecardId, target)
  const create = useCreateCommentThread(scorecardId, target)
  const mentionable = threads.data?.mentionable ?? []
  return (
    <section aria-labelledby={headingId} className="mt-6 min-w-0">
      <h2 id={headingId} className={headingClassName}>
        {title}
      </h2>
      {threads.isError ? (
        <p role="alert" className="mt-2 text-sm font-medium text-status-r break-words">
          Could not load the discussion: {errorText(threads.error)}
        </p>
      ) : !threads.data ? (
        <p role="status" aria-busy="true" className="mt-2 text-sm">
          Loading the discussion…
        </p>
      ) : (
        <>
          {threads.data.threads.length === 0 ? (
            <p className="mt-2 text-sm text-ink/80">No comments yet.</p>
          ) : (
            <ul className="mt-2 space-y-3">
              {threads.data.threads.map((t) => (
                <Thread key={t.id} scorecardId={scorecardId} target={target} thread={t} mentionable={mentionable} />
              ))}
            </ul>
          )}
          <Composer
            label="Start a thread"
            submitLabel="Comment"
            mentionable={mentionable}
            pending={create.isPending}
            error={create.error}
            onSubmit={(text, mentions) => create.mutateAsync({ text, mentions })}
          />
        </>
      )}
    </section>
  )
}
