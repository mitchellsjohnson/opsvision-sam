import clsx from 'clsx'
import { CircleCheckBig } from 'lucide-react'
import { useId, type ReactNode } from 'react'
import { Link, useLocation, useParams, useSearchParams } from 'react-router'
import { useMe, useMembers, useWorkList, type WorkList, type WorkTask } from '../../api/queries'
import { endMonth, parsePeriod, periodLabel } from '../../lib/period'
import { usePeriodState } from '../../shell/usePeriodState'
import { usePhone } from '../../ui/usePhone'
import { isPending } from '../admin/adminModel'
import { secondaryButton } from '../admin/formUi'
import { ownerValue, parseOwner } from '../close/closeBoard'
import { shortDate } from '../scorecard/format'
import {
  CATEGORIES,
  CATEGORY_ORDER,
  actionLabel,
  defaultWorkFilters,
  isDefaultWork,
  readWorkFilters,
  taskHref,
  workEmptyKind,
  workQuery,
  writeWorkFilters,
  type WorkFilters,
} from './workList'

const linkButton =
  'inline-flex items-center justify-center rounded-md border border-ink/40 bg-white px-3 text-sm font-medium text-accent-deep hover:bg-cream focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-deep'
const callout = 'mt-4 rounded-lg border border-ink/20 bg-white p-4 text-sm'

function ownerText(t: WorkTask): string {
  if (!t.owner) return 'Unassigned'
  if (t.owner.state === 'former') return `${t.owner.name || 'Former member'} (no longer a member)`
  return t.owner.name
}

function Urgency({ task }: { task: WorkTask }) {
  return task.overdue ? (
    <span className="inline-flex items-center whitespace-nowrap rounded-full bg-status-r-bg px-2 py-0.5 text-xs font-semibold text-status-r">Overdue</span>
  ) : (
    <span className="inline-flex items-center whitespace-nowrap rounded-full bg-cream px-2 py-0.5 text-xs font-semibold text-accent-deep">To do</span>
  )
}

function CategoryLabel({ task }: { task: WorkTask }) {
  const { label, Icon } = CATEGORIES[task.category]
  return (
    <span className="inline-flex items-center gap-1.5 text-xs text-ink/80">
      <Icon aria-hidden="true" className="size-3.5 shrink-0" />
      {label}
    </span>
  )
}

function dueText(task: WorkTask, asOf: string): string {
  return task.dueDate ? `Due ${shortDate(task.dueDate, Number(asOf.slice(0, 4)))}` : 'No due date'
}

function OwnerFilter({ filters, isAdmin, onChange }: { filters: WorkFilters; isAdmin: boolean; onChange: (f: WorkFilters) => void }) {
  const id = useId()
  const members = useMembers({ enabled: isAdmin })
  if (!isAdmin) return null
  const value = ownerValue(filters.owner)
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

function CategoryChips({ filters, counts, onChange }: { filters: WorkFilters; counts: WorkList['counts']; onChange: (f: WorkFilters) => void }) {
  return (
    <div role="group" aria-label="Filter by category" className="flex min-w-0 flex-wrap gap-2">
      {CATEGORY_ORDER.map((c) => {
        const { label, Icon } = CATEGORIES[c]
        const pressed = filters.categories.includes(c)
        return (
          <button
            key={c}
            type="button"
            aria-pressed={pressed}
            onClick={() => onChange({ ...filters, categories: pressed ? filters.categories.filter((x) => x !== c) : [...filters.categories, c] })}
            className={clsx(
              'flex min-h-9 items-center gap-1.5 rounded-lg border bg-white px-3 py-1 text-sm',
              'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-deep',
              pressed ? 'border-accent bg-accent/[0.08] ring-1 ring-inset ring-accent' : 'border-ink/20 hover:bg-cream',
            )}
          >
            <Icon aria-hidden="true" className="size-4 shrink-0" />
            {label}
            <span className="font-semibold tabular-nums">{counts[c]}</span>
          </button>
        )
      })}
    </div>
  )
}

interface RowsProps {
  list: WorkList
  caption: string
  hrefOf: (t: WorkTask) => string
}

function TaskLink({ task, href, className }: { task: WorkTask; href: string; className: string }) {
  return (
    <Link to={href} className={className}>
      {actionLabel(task)}
      <span className="sr-only">{`, ${task.title}`}</span>
    </Link>
  )
}

function WorkTable({ list, caption, hrefOf }: RowsProps) {
  const cell = 'border-b border-ink/10 px-3 py-2.5 break-words'
  return (
    <div className="mt-3 min-w-0 rounded-lg border border-ink/20 bg-white">
      <table className="w-full border-separate border-spacing-0 text-sm">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr className="text-left text-xs text-ink/70">
            {['Task', 'Owner', 'Due', 'Urgency'].map((h) => (
              <th key={h} scope="col" className="border-b border-ink/10 px-3 py-2 font-medium">
                {h}
              </th>
            ))}
            <th scope="col" className="border-b border-ink/10 px-3 py-2 font-medium">
              <span className="sr-only">Action</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {list.tasks.map((t) => (
            <tr key={t.id} className="align-top">
              <th scope="row" className={clsx(cell, 'text-left font-medium')}>
                {t.title}
                <span className="mt-0.5 block text-xs font-normal text-ink/70">{t.detail}</span>
                <span className="mt-1 block">
                  <CategoryLabel task={t} />
                </span>
              </th>
              <td className={cell}>{ownerText(t)}</td>
              <td className={cell}>{dueText(t, list.asOf)}</td>
              <td className={cell}>
                <Urgency task={t} />
              </td>
              <td className={clsx(cell, 'text-right')}>
                <TaskLink task={t} href={hrefOf(t)} className={clsx(linkButton, 'h-8 whitespace-nowrap')} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function WorkCards({ list, caption, hrefOf }: RowsProps) {
  return (
    <ul aria-label={caption} className="mt-3 min-w-0 space-y-2">
      {list.tasks.map((t) => (
        <li key={t.id} className="min-w-0 rounded-lg border border-ink/20 bg-white p-3 text-sm">
          <div className="flex min-w-0 flex-wrap items-start justify-between gap-2">
            <p className="min-w-0 font-semibold break-words">{t.title}</p>
            <Urgency task={t} />
          </div>
          <p className="mt-1 min-w-0 text-ink/80 break-words">{t.detail}</p>
          <p className="mt-1 min-w-0 text-ink/80 break-words">{`${ownerText(t)} · ${dueText(t, list.asOf)}`}</p>
          <div className="mt-1">
            <CategoryLabel task={t} />
          </div>
          <TaskLink task={t} href={hrefOf(t)} className={clsx(linkButton, 'mt-3 h-10 w-full')} />
        </li>
      ))}
    </ul>
  )
}

export function WorkListPage() {
  const { sc = '' } = useParams()
  const { search } = useLocation()
  const [params, setParams] = useSearchParams()
  const [view, update] = usePeriodState()
  const me = useMe()
  const phone = usePhone()
  const role = me.data?.role
  const parsed = parsePeriod(view.period)
  const isMonth = parsed?.grain === 'month'
  const fy = view.fiscalYearStartMonth
  const hasList = role === 'admin' || role === 'contributor'
  const filters = readWorkFilters(params)
  const list = useWorkList(sc, isMonth && view.ready && hasList ? workQuery(view.period, filters) : null)
  const monthLabel = parsed ? periodLabel(parsed, fy) : view.period

  const heading = <h1 className="text-2xl font-semibold text-accent-deep break-words">{isMonth ? `Tasks · ${monthLabel}` : 'Tasks'}</h1>

  if (role === 'viewer') {
    return (
      <div className="min-w-0">
        {heading}
        <p className={callout}>The work list is for admins and contributors. You have nothing to do here.</p>
      </div>
    )
  }

  if (!isMonth) {
    const last = endMonth(view.period)
    const lastParsed = parsePeriod(last)
    return (
      <div className="min-w-0">
        {heading}
        <div className={callout}>
          <p>Tasks are listed one month at a time.</p>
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
  if (list.isError) {
    content = (
      <div role="alert" className="mt-4 rounded-md border border-status-r bg-status-r-bg p-4 text-sm break-words">
        Could not load the tasks: {list.error.message}
      </div>
    )
  } else if (!list.data || !role) {
    content = (
      <p role="status" aria-busy="true" className="mt-4 text-sm">
        Loading the tasks…
      </p>
    )
  } else {
    const data = list.data
    const { counts } = data
    const setFilters = (f: WorkFilters) => setParams((prev) => writeWorkFilters(prev, f))
    const clear = () => setFilters(defaultWorkFilters)
    const empty = workEmptyKind(data, filters)
    const caption = `Tasks for ${monthLabel}, most urgent first`
    const rowsProps: RowsProps = { list: data, caption, hrefOf: (t) => taskHref(sc, view.period, t, search) }

    let body: ReactNode
    if (empty === 'all-clear') {
      body = (
        <p role="status" className="mt-4 flex items-start gap-2 rounded-lg border border-status-g bg-status-g-bg p-3 text-sm font-medium text-status-g">
          <CircleCheckBig aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
          {`Nothing is waiting on you for ${monthLabel}.`}
        </p>
      )
    } else if (empty === 'no-match') {
      body = (
        <div className={callout}>
          <p>No tasks match these filters.</p>
          <button type="button" className={clsx(secondaryButton, 'mt-2 min-h-9')} onClick={clear}>
            Clear filters
          </button>
        </div>
      )
    } else {
      body = phone ? <WorkCards {...rowsProps} /> : <WorkTable {...rowsProps} />
    }

    content = (
      <>
        <p className="mt-1 text-sm break-words">
          {`${counts.total} open · ${counts.overdue} overdue`}
          {role === 'contributor' && <span className="text-ink/70"> · assigned to you</span>}
        </p>
        <div className="mt-4 flex min-w-0 flex-col gap-3 sm:flex-row sm:flex-wrap sm:items-end">
          <OwnerFilter filters={filters} isAdmin={role === 'admin'} onChange={setFilters} />
          <CategoryChips filters={filters} counts={counts} onChange={setFilters} />
          <label className="flex min-h-9 items-center gap-2 text-sm">
            <input
              type="checkbox"
              className="size-4 accent-accent"
              checked={filters.includeUnitCells}
              onChange={(e) => setFilters({ ...filters, includeUnitCells: e.target.checked })}
            />
            Include org unit results
          </label>
          {!isDefaultWork(filters) && empty !== 'no-match' && (
            <button type="button" className={clsx(secondaryButton, 'min-h-9 self-start sm:self-auto')} onClick={clear}>
              Clear filters
            </button>
          )}
        </div>
        <p role="status" className="mt-2 text-xs text-ink/70">
          {`Showing ${data.tasks.length} ${data.tasks.length === 1 ? 'task' : 'tasks'}`}
        </p>
        {body}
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
