import clsx from 'clsx'
import { CircleCheckBig, Lock, LockOpen } from 'lucide-react'
import { useId, type ReactNode } from 'react'
import { Link, useLocation, useParams, useSearchParams } from 'react-router'
import { CommentsPanel } from '../comments/CommentsPanel'
import {
  useCloseBoard,
  useMe,
  useMembers,
  useOrgUnits,
  useScorecards,
  type CloseBoard,
  type CloseBoardRow,
  type CloseState,
} from '../../api/queries'
import { endMonth, parsePeriod, periodLabel } from '../../lib/period'
import { usePeriodState } from '../../shell/usePeriodState'
import { usePhone } from '../../ui/usePhone'
import { isPending } from '../admin/adminModel'
import { secondaryButton } from '../admin/formUi'
import { formatDateTime } from '../scorecard/format'
import {
  CLOSE_STATES,
  STATE_ORDER,
  allDone,
  boardQuery,
  byMetric,
  defaultFilters,
  dueText,
  emptyKind,
  entryHref,
  isDefault,
  ownerValue,
  parseOwner,
  readFilters,
  summaryHref,
  writeFilters,
  type BoardFilters,
} from './closeBoard'

const linkButton =
  'inline-flex items-center justify-center rounded-md border border-ink/40 bg-white px-3 text-sm font-medium text-accent-deep hover:bg-cream focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-deep'
const callout = 'mt-4 rounded-lg border border-ink/20 bg-white p-4 text-sm'

function CloseStateBadge({ state }: { state: CloseState }) {
  const { label, Icon, tone } = CLOSE_STATES[state]
  return (
    <span className={clsx('inline-flex items-center gap-1 whitespace-nowrap rounded-full px-2 py-0.5 text-xs font-semibold', tone)}>
      <Icon aria-hidden="true" className="size-3.5 shrink-0" />
      {label}
    </span>
  )
}

function ownerText(row: CloseBoardRow): string {
  if (!row.owner) return 'Unassigned'
  if (row.owner.state === 'former') return `${row.owner.name || 'Former member'} (no longer a member)`
  return row.owner.name
}

function LockLine({ lock }: { lock: CloseBoard['lock'] }) {
  if (!lock) {
    return (
      <p className="mt-1 inline-flex items-center gap-1.5 text-sm text-ink/80">
        <LockOpen aria-hidden="true" className="size-4 shrink-0" />
        Open for data entry
      </p>
    )
  }
  const when = lock.lockedAt ? ` since ${formatDateTime(lock.lockedAt)}` : ''
  return (
    <p className="mt-1 inline-flex items-start gap-1.5 text-sm font-medium break-words">
      <Lock aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      {`Locked${when}${lock.reason ? `: ${lock.reason}` : ''}`}
    </p>
  )
}

function OwnerFilter({ filters, isAdmin, onChange }: { filters: BoardFilters; isAdmin: boolean; onChange: (f: BoardFilters) => void }) {
  const id = useId()
  const members = useMembers({ enabled: isAdmin })
  const value = ownerValue(filters.owner)
  if (isAdmin) {
    const people = (members.data ?? [])
      .filter((m) => !isPending(m.userId))
      .map((m) => ({ id: m.userId, name: m.name.trim() || m.email || m.userId }))
      .sort((a, b) => a.name.localeCompare(b.name))
    const unknown = filters.owner.kind === 'user' && !people.some((p) => p.id === value)
    return (
      <div className="flex min-w-0 flex-col text-xs font-medium">
        <label htmlFor={`${id}-owner`}>Owner</label>
        <select
          id={`${id}-owner`}
          value={value}
          onChange={(e) => onChange({ ...filters, owner: parseOwner(e.target.value) })}
          className="mt-1 h-9 w-full min-w-0 rounded-md border border-ink/30 bg-white px-2 text-sm sm:w-auto"
        >
          <option value="all">Everyone</option>
          <option value="mine">Assigned to me</option>
          <option value="unassigned">Unassigned</option>
          {people.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
          {unknown && <option value={value}>{value}</option>}
        </select>
      </div>
    )
  }
  return (
    <fieldset className="min-w-0">
      <legend className="text-xs font-medium">Show</legend>
      <div className="mt-1 flex flex-wrap gap-x-4 gap-y-1">
        {(['mine', 'all'] as const).map((kind) => (
          <label key={kind} className="flex min-h-9 items-center gap-2 text-sm">
            <input
              type="radio"
              name={`${id}-owner`}
              className="size-4 accent-accent"
              checked={filters.owner.kind === kind}
              onChange={() => onChange({ ...filters, owner: { kind } })}
            />
            {kind === 'mine' ? 'My items' : 'All items'}
          </label>
        ))}
      </div>
    </fieldset>
  )
}

function StateChips({ filters, counts, onChange }: { filters: BoardFilters; counts: CloseBoard['counts']; onChange: (f: BoardFilters) => void }) {
  return (
    <div role="group" aria-label="Filter by state" className="flex min-w-0 flex-wrap gap-2">
      {STATE_ORDER.map((s) => {
        const { label, Icon, count } = CLOSE_STATES[s]
        const pressed = filters.states.includes(s)
        return (
          <button
            key={s}
            type="button"
            aria-pressed={pressed}
            onClick={() => onChange({ ...filters, states: pressed ? filters.states.filter((x) => x !== s) : [...filters.states, s] })}
            className={clsx(
              'flex min-h-9 items-center gap-1.5 rounded-lg border bg-white px-3 py-1 text-sm',
              'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-deep',
              pressed ? 'border-accent bg-accent/[0.08] ring-1 ring-inset ring-accent' : 'border-ink/20 hover:bg-cream',
            )}
          >
            <Icon aria-hidden="true" className="size-4 shrink-0" />
            {label}
            <span className="font-semibold tabular-nums">{counts[count]}</span>
          </button>
        )
      })}
    </div>
  )
}

function EnterLink({ row, href, className }: { row: CloseBoardRow; href: string; className: string }) {
  return (
    <Link to={href} className={className}>
      {row.canEnter ? 'Enter data' : 'View in Enter data'}
      <span className="sr-only">{`, ${row.metricName}, ${row.subjectName}`}</span>
    </Link>
  )
}

interface RowsProps {
  rows: CloseBoardRow[]
  board: CloseBoard
  caption: string
  hrefOf: (row: CloseBoardRow) => string
  periodText: (row: CloseBoardRow) => string
}

function CloseTable({ rows, board, caption, hrefOf, periodText }: RowsProps) {
  const cell = 'border-b border-ink/10 px-3 py-2.5 break-words'
  return (
    <div className="mt-3 min-w-0 rounded-lg border border-ink/20 bg-white">
      <table className="w-full border-separate border-spacing-0 text-sm">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr className="text-left text-xs text-ink/70">
            {['Subject', 'Owner', 'Due', 'State'].map((h) => (
              <th key={h} scope="col" className="border-b border-ink/10 px-3 py-2 font-medium">
                {h}
              </th>
            ))}
            <th scope="col" className="border-b border-ink/10 px-3 py-2 font-medium">
              <span className="sr-only">Action</span>
            </th>
          </tr>
        </thead>
        {byMetric(rows).map((g) => (
          <tbody key={g.metricKey}>
            <tr>
              <th
                scope="rowgroup"
                colSpan={5}
                className="border-b border-ink/10 bg-cream/60 px-3 py-1.5 text-left text-xs font-semibold text-ink break-words"
              >
                {g.metricName}
              </th>
            </tr>
            {g.rows.map((r) => (
              <tr key={r.subjectId} className="align-top">
                <th scope="row" className={clsx(cell, 'text-left font-medium')}>
                  {r.subjectName}
                  {periodText(r) && <span className="block text-xs font-normal text-ink/70">{periodText(r)}</span>}
                </th>
                <td className={cell}>{ownerText(r)}</td>
                <td className={cell}>{dueText(r, board.asOf)}</td>
                <td className={cell}>
                  <CloseStateBadge state={r.state} />
                </td>
                <td className={clsx(cell, 'text-right')}>
                  <EnterLink row={r} href={hrefOf(r)} className={clsx(linkButton, 'h-8 whitespace-nowrap')} />
                </td>
              </tr>
            ))}
          </tbody>
        ))}
      </table>
    </div>
  )
}

function CloseCards({ rows, board, caption, hrefOf, periodText }: RowsProps) {
  const id = useId()
  return (
    <div aria-label={caption} role="region" className="mt-3 min-w-0 space-y-4">
      {byMetric(rows).map((g, i) => (
        <section key={g.metricKey} aria-labelledby={`${id}-${i}`} className="min-w-0">
          <h3 id={`${id}-${i}`} className="text-sm font-semibold break-words">
            {g.metricName}
          </h3>
          <ul className="mt-2 min-w-0 space-y-2">
            {g.rows.map((r) => (
              <li key={r.subjectId} className="min-w-0 rounded-lg border border-ink/20 bg-white p-3 text-sm">
                <div className="flex min-w-0 flex-wrap items-start justify-between gap-2">
                  <p className="min-w-0 font-semibold break-words">
                    {r.subjectName}
                    {periodText(r) && <span className="block text-xs font-normal text-ink/70">{periodText(r)}</span>}
                  </p>
                  <CloseStateBadge state={r.state} />
                </div>
                <p className="mt-1 min-w-0 text-ink/80 break-words">{`${ownerText(r)} · ${dueText(r, board.asOf)}`}</p>
                <EnterLink row={r} href={hrefOf(r)} className={clsx(linkButton, 'mt-3 h-10 w-full')} />
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  )
}

function SummariesNeeded({ board, hrefOf }: { board: CloseBoard; hrefOf: (s: CloseBoard['execSummaries']['needed'][number]) => string }) {
  const { counts, needed } = board.execSummaries
  const sentence =
    counts.required === 0
      ? 'No exec summary is required this month.'
      : counts.missing + counts.stale === 0
        ? `All ${counts.required} required exec summaries are written.`
        : `${counts.missing} of ${counts.required} required exec summaries still needed${counts.stale > 0 ? `, ${counts.stale} to review` : ''}.`
  return (
    <section aria-labelledby="close-summaries" className="mt-8 min-w-0">
      <h2 id="close-summaries" className="text-lg font-semibold text-accent-deep">
        Exec summaries
      </h2>
      <p className="mt-1 text-sm break-words">{sentence}</p>
      {needed.length > 0 && (
        <ul className="mt-2 min-w-0 space-y-1 text-sm">
          {needed.map((s) => (
            <li key={s.metricKey} className="flex min-w-0 flex-wrap items-center gap-x-2">
              <Link to={hrefOf(s)} className="min-w-0 font-medium text-accent-deep underline break-words hover:no-underline">
                {s.metricName}
              </Link>
              <span className="text-xs text-ink/80">{s.state === 'stale' ? 'To review' : 'Needed'}</span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

export function CloseBoardPage() {
  const { sc = '' } = useParams()
  const { search } = useLocation()
  const [params, setParams] = useSearchParams()
  const [view, update] = usePeriodState()
  const me = useMe()
  const scorecards = useScorecards()
  const units = useOrgUnits()
  const phone = usePhone()
  const role = me.data?.role
  const fy = view.fiscalYearStartMonth
  const parsed = parsePeriod(view.period)
  const isMonth = parsed?.grain === 'month'
  const filters = role ? readFilters(params, role) : null
  const board = useCloseBoard(sc, isMonth && view.ready && filters ? boardQuery(view.period, view.scope, filters) : null)

  const monthLabel = parsed ? periodLabel(parsed, fy) : view.period
  const scorecardName = scorecards.data?.scorecards.find((s) => s.id === sc)?.name ?? 'this scorecard'
  const unitName = view.scope ? (units.data?.units.find((u) => u.id === view.scope)?.name ?? 'the selected unit') : ''

  const heading = (
    <h1 className="text-2xl font-semibold text-accent-deep break-words">{isMonth ? `Close · ${monthLabel}` : 'Close'}</h1>
  )

  if (!isMonth) {
    const last = endMonth(view.period)
    const lastParsed = parsePeriod(last)
    return (
      <div className="min-w-0">
        {heading}
        <div className={callout}>
          <p>The close board shows one month at a time.</p>
          {lastParsed && (
            <button type="button" className={clsx(secondaryButton, 'mt-2 min-h-9')} onClick={() => update({ period: last })}>
              {`Show ${periodLabel(lastParsed, fy)}`}
            </button>
          )}
        </div>
      </div>
    )
  }

  let content: ReactNode
  if (board.isError) {
    content = (
      <div role="alert" className="mt-4 rounded-md border border-status-r bg-status-r-bg p-4 text-sm break-words">
        Could not load the close board: {board.error.message}
      </div>
    )
  } else if (!board.data || !filters || !role) {
    content = (
      <p role="status" aria-busy="true" className="mt-4 text-sm">
        Loading the close board…
      </p>
    )
  } else {
    const data = board.data
    const { counts } = data
    const setFilters = (f: BoardFilters) => setParams((prev) => writeFilters(prev, f, role))
    const clear = () => setFilters(defaultFilters(role))
    const done = counts.received + counts.overridden + counts.notApplicable
    const empty = emptyKind(data, filters)
    const caption = `Close items for ${monthLabel}${unitName ? ` in ${unitName}` : ''}, by metric`
    const rowsProps: RowsProps = {
      rows: data.rows,
      board: data,
      caption,
      hrefOf: (r) => entryHref(sc, view.period, r, search),
      periodText: (r) => {
        const p = r.period === view.period ? null : parsePeriod(r.period)
        return p ? periodLabel(p, fy) : ''
      },
    }

    let rows: ReactNode
    if (empty === 'nothing-expected') {
      rows = <p className={callout}>{`Nothing is expected for ${scorecardName}${unitName ? ` in ${unitName}` : ''} in ${monthLabel}.`}</p>
    } else if (empty === 'owns-nothing') {
      rows = (
        <div className={callout}>
          <p>{`You own nothing in ${monthLabel}${unitName ? ` in ${unitName}` : ''}.`}</p>
          <button type="button" className={clsx(secondaryButton, 'mt-2 min-h-9')} onClick={() => setFilters({ owner: { kind: 'all' }, states: [] })}>
            Show all items
          </button>
        </div>
      )
    } else if (empty === 'no-match') {
      rows = (
        <div className={callout}>
          <p>No items match these filters.</p>
          {!isDefault(filters, role) && (
            <button type="button" className={clsx(secondaryButton, 'mt-2 min-h-9')} onClick={clear}>
              Clear filters
            </button>
          )}
        </div>
      )
    } else {
      rows = phone ? <CloseCards {...rowsProps} /> : <CloseTable {...rowsProps} />
    }

    content = (
      <>
        <LockLine lock={data.lock} />
        <p className="mt-1 text-sm break-words">
          {`${done} of ${counts.total} in · ${counts.missing} missing · ${counts.late} late`}
          <span className="text-ink/70">{` · ${unitName ? `In ${unitName}` : 'All units'}`}</span>
        </p>

        {allDone(counts) && (
          <p role="status" className="mt-3 flex items-start gap-2 rounded-lg border border-status-g bg-status-g-bg p-3 text-sm font-medium text-status-g">
            <CircleCheckBig aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
            {`Everything expected for ${monthLabel} is in.`}
          </p>
        )}

        <section aria-labelledby="close-items" className="mt-6 min-w-0">
          <h2 id="close-items" className="text-lg font-semibold text-accent-deep">
            Items
          </h2>
          <div className="mt-2 flex min-w-0 flex-col gap-3 sm:flex-row sm:flex-wrap sm:items-end">
            <OwnerFilter filters={filters} isAdmin={role === 'admin'} onChange={setFilters} />
            <StateChips filters={filters} counts={counts} onChange={setFilters} />
            {!isDefault(filters, role) && empty !== 'no-match' && (
              <button type="button" className={clsx(secondaryButton, 'min-h-9 self-start sm:self-auto')} onClick={clear}>
                Clear filters
              </button>
            )}
          </div>
          <p role="status" className="mt-2 text-xs text-ink/70">
            {`Showing ${data.rows.length} of ${counts.total} items`}
          </p>
          {rows}
        </section>

        <SummariesNeeded board={data} hrefOf={(s) => summaryHref(sc, view.period, s, search)} />

        <CommentsPanel scorecardId={sc} target={{ kind: 'period', period: view.period }} />
      </>
    )
  }

  return (
    <div className="min-w-0">
      {heading}
      {content}
    </div>
  )
}
