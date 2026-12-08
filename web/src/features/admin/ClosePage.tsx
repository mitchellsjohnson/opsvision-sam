import clsx from 'clsx'
import { AlertTriangle } from 'lucide-react'
import { useRef, useState, type FormEvent, type ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { ApiError } from '../../api/errors'
import {
  useAssignCloseOwners,
  useCloseConfig,
  useFiscalYearStartMonth,
  useMembers,
  useOrgLevels,
  useOrgTree,
  usePutCloseConfig,
  useScorecards,
  useVersions,
  type AssignCloseOwnersRequest,
  type CloseConfig,
  type DueRule,
  type Membership,
  type Methodology,
  type Metric,
} from '../../api/queries'
import { currentMonth } from '../../lib/period'
import { OwnerName } from '../../ui/OwnerName'
import { versionInForce } from '../scorecard/viewRequest'
import { NO_ERRORS, displayName, errorsFrom, flattenTree, forField, isPending, unclaimed, type FormErrors } from './adminModel'
import { FormActions, FormDialog, FormError, QueryState, SelectField, primaryButton, useFocusOnError } from './formUi'
import { CheckList } from './ScopeEditor'

const MAX_DUE_DAYS = 25
const UNASSIGN = '__unassign__'

interface CategoryGroup {
  id: string
  name: string
  metrics: Metric[]
}

function groupByCategory(content: Methodology): CategoryGroup[] {
  const groups: CategoryGroup[] = [...content.categories]
    .sort((a, b) => a.order - b.order)
    .map((c) => ({ id: c.id, name: c.name, metrics: content.metrics.filter((m) => m.categoryId === c.id) }))
  const known = new Set(groups.map((g) => g.id))
  const rest = content.metrics.filter((m) => !known.has(m.categoryId))
  if (rest.length > 0) groups.push({ id: '', name: 'No category', metrics: rest })
  return groups.filter((g) => g.metrics.length > 0)
}

function daysLabel(days: number): string {
  return `${days} business ${days === 1 ? 'day' : 'days'} after month end`
}

function ruleOf(days: number): DueRule {
  return { kind: 'business_days_after_month_end', days }
}

function metricDaysOf(config: CloseConfig): Record<string, number> {
  return Object.fromEntries(config.metrics.flatMap((m) => (m.dueRule ? [[m.metricKey, m.dueRule.days]] : [])))
}

function sameDays(a: Record<string, number>, b: Record<string, number>): boolean {
  const keys = new Set([...Object.keys(a), ...Object.keys(b)])
  return [...keys].every((k) => (a[k] ?? 0) === (b[k] ?? 0))
}

function sameRules(c: CloseConfig, days: number, perMetric: Record<string, number>): boolean {
  return (c.dueRule?.days ?? 0) === days && sameDays(metricDaysOf(c), perMetric)
}

const DAY_CHOICES = Array.from({ length: MAX_DUE_DAYS }, (_, i) => ({ value: String(i + 1), label: daysLabel(i + 1) }))

function GroupedTable({
  caption,
  columns,
  groups,
  row,
  stacked = false,
}: {
  caption: string
  columns: readonly string[]
  groups: readonly CategoryGroup[]
  row: (m: Metric) => ReactNode
  stacked?: boolean
}) {
  return (
    <div className="overflow-x-auto">
      <table className={clsx('w-full text-left text-sm', stacked && 'block sm:table')}>
        <caption className="sr-only">{caption}</caption>
        <thead className={clsx(stacked && 'hidden sm:table-header-group')}>
          <tr className="border-b border-ink/20">
            {columns.map((c) => (
              <th key={c} scope="col" className="py-2 pr-4 font-semibold">
                {c}
              </th>
            ))}
          </tr>
        </thead>
        {groups.map((g) => (
          <tbody key={g.id} className={clsx(stacked && 'block sm:table-row-group')}>
            <tr className={clsx(stacked && 'block sm:table-row')}>
              <th
                scope="colgroup"
                colSpan={columns.length}
                className={clsx('bg-cream px-2 py-1 font-semibold', stacked && 'block sm:table-cell')}
              >
                {g.name}
              </th>
            </tr>
            {g.metrics.map(row)}
          </tbody>
        ))}
      </table>
    </div>
  )
}

function DueDatesForm({
  sc,
  config,
  groups,
  onSaved,
  onConflict,
}: {
  sc: string
  config: CloseConfig
  groups: readonly CategoryGroup[]
  onSaved: (notice: string) => void
  onConflict: () => void
}) {
  const put = usePutCloseConfig(sc)
  const { formRef, focusErrors } = useFocusOnError()
  const [errors, setErrors] = useState<FormErrors>(NO_ERRORS)
  const [base, setBase] = useState(config)
  const [defaultDays, setDefaultDays] = useState(base.dueRule?.days ?? 0)
  const [metricDays, setMetricDays] = useState(() => metricDaysOf(base))
  const shown = new Set(groups.flatMap((g) => g.metrics.map((m) => m.key)))

  // Edits survive a newer config, such as one an owner assignment wrote. They keep the revision they
  // started from unless its due rules are unchanged, so a real concurrent change still gets the 409.
  if (config.revision !== base.revision) {
    const edited = !sameRules(base, defaultDays, metricDays)
    if (!edited || sameRules(config, defaultDays, metricDays)) {
      setBase(config)
      setDefaultDays(config.dueRule?.days ?? 0)
      setMetricDays(metricDaysOf(config))
    } else if (sameRules(config, base.dueRule?.days ?? 0, metricDaysOf(base))) {
      setBase(config)
    }
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (sameRules(base, defaultDays, metricDays)) {
      onSaved('Nothing changed. The due dates are already saved.')
      return
    }
    const unshownOverrides = base.metrics.filter((m) => m.dueRule && !shown.has(m.metricKey)).map((m) => m.metricKey)
    const keys = [...shown, ...unshownOverrides]
    try {
      await put.mutateAsync({
        ...(defaultDays > 0 ? { dueRule: ruleOf(defaultDays) } : {}),
        metricDueRules: keys.flatMap((k) => (metricDays[k] ? [{ metricKey: k, dueRule: ruleOf(metricDays[k]) }] : [])),
        expectedRevision: base.revision,
      })
      onSaved('Saved the due dates.')
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        onConflict()
        return
      }
      setErrors(errorsFrom(err))
      focusErrors()
    }
  }

  // An edit made during a save would keep the revision that save replaces, so the next save would be a false 409.
  const saving = put.isPending
  const defaultLabel = defaultDays > 0 ? `Use default (${defaultDays} business days)` : 'Use default (no due date)'
  return (
    <form ref={formRef} onSubmit={submit} noValidate className="space-y-4">
      <SelectField
        className="max-w-sm"
        label="Default due date"
        hint="Business days are Monday to Friday after the last day of the month. Holidays are not skipped."
        value={String(defaultDays)}
        errors={forField(errors, 'dueRule')}
        options={[{ value: '0', label: 'No due date' }, ...DAY_CHOICES]}
        disabled={saving}
        onChange={(e) => setDefaultDays(Number(e.target.value))}
      />
      <GroupedTable
        caption="Due date per metric"
        columns={['Metric', 'Due date']}
        groups={groups}
        stacked
        row={(m) => (
          <tr key={m.key} className="block border-b border-ink/10 py-2 sm:table-row sm:py-0">
            <th scope="row" className="block pb-1 font-medium sm:table-cell sm:py-2 sm:pr-4">
              {m.name}
            </th>
            <td className="block sm:table-cell sm:py-2">
              <select
                aria-label={`Due date for ${m.name}`}
                className="block w-full rounded-md border border-ink/40 bg-white px-2 py-1.5 text-sm sm:min-w-72"
                value={String(metricDays[m.key] ?? 0)}
                disabled={saving}
                onChange={(e) => setMetricDays((d) => ({ ...d, [m.key]: Number(e.target.value) }))}
              >
                {[{ value: '0', label: defaultLabel }, ...DAY_CHOICES].map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
            </td>
          </tr>
        )}
      />
      <FormError messages={unclaimed(errors, ['dueRule'])} />
      <button type="submit" className={primaryButton} disabled={saving}>
        {saving ? 'Saving…' : 'Save due dates'}
      </button>
    </form>
  )
}

function assignedNotice(changed: number, owner: Membership | undefined): string {
  if (changed > 0) return `Updated ${changed} ${changed === 1 ? 'assignment' : 'assignments'}.`
  return owner
    ? `Nothing changed. ${displayName(owner)} already owns those assignments.`
    : 'Nothing changed. Those assignments already had no owner.'
}

function AssignOwnersForm({
  sc,
  groups,
  month,
  close,
  onAssigned,
}: {
  sc: string
  groups: readonly CategoryGroup[]
  month: string
  close: () => void
  onAssigned: (notice: string) => void
}) {
  const assign = useAssignCloseOwners(sc)
  const members = useMembers()
  const tree = useOrgTree(month)
  const levels = useOrgLevels()
  const { formRef, focusErrors } = useFocusOnError()
  const [errors, setErrors] = useState<FormErrors>(NO_ERRORS)
  const [owner, setOwner] = useState('')
  const [categoryIds, setCategoryIds] = useState<string[]>([])
  const [metricKeys, setMetricKeys] = useState<string[]>([])
  const [orgUnitId, setOrgUnitId] = useState('')
  const [includeItems, setIncludeItems] = useState(true)

  const people = (members.data ?? []).filter((m) => !isPending(m.userId)).sort((a, b) => displayName(a).localeCompare(displayName(b)))
  const levelName = new Map((levels.data ?? []).map((l) => [l.id, l.name]))
  const units = flattenTree(tree.data?.roots ?? [])

  async function submit(e: FormEvent) {
    e.preventDefault()
    const problems: FormErrors = { fields: {}, general: [] }
    if (owner === '') problems.fields.ownerUserId = ['Choose an owner, or Unassign.']
    if (categoryIds.length === 0 && metricKeys.length === 0) {
      problems.fields.categoryIds = ['Choose at least one category or metric.']
    }
    if (Object.keys(problems.fields).length > 0) {
      setErrors(problems)
      focusErrors()
      return
    }
    const body: AssignCloseOwnersRequest = {
      ownerUserId: owner === UNASSIGN ? null : owner,
      ...(categoryIds.length > 0 ? { categoryIds } : {}),
      ...(metricKeys.length > 0 ? { metricKeys } : {}),
      ...(orgUnitId !== '' ? { orgUnitId } : {}),
      includeItems,
    }
    try {
      const result = await assign.mutateAsync(body)
      onAssigned(assignedNotice(result.changed, people.find((m) => m.userId === owner)))
      close()
    } catch (err) {
      setErrors(errorsFrom(err))
      focusErrors()
    }
  }

  return (
    <form ref={formRef} onSubmit={submit} noValidate className="space-y-3">
      <QueryState isPending={members.isPending} error={members.error} what="members" />
      <SelectField
        label="Owner"
        value={owner}
        errors={forField(errors, 'ownerUserId')}
        options={[
          { value: '', label: 'Choose an owner' },
          ...people.map((m) => ({ value: m.userId, label: displayName(m) })),
          { value: UNASSIGN, label: 'Unassign' },
        ]}
        onChange={(e) => setOwner(e.target.value)}
      />
      <CheckList
        legend="Categories"
        searchLabel="Search categories"
        hint="Every metric in these categories."
        noneSelected="None selected."
        choices={groups.filter((g) => g.id !== '').map((g) => ({ value: g.id, label: g.name, detail: `${g.metrics.length} metrics` }))}
        selected={categoryIds}
        onChange={setCategoryIds}
        errors={forField(errors, 'categoryIds')}
      />
      <CheckList
        legend="Metrics"
        searchLabel="Search metrics"
        hint="Also these metrics."
        noneSelected="None selected."
        choices={groups.flatMap((g) => g.metrics.map((m) => ({ value: m.key, label: m.name, detail: g.name })))}
        selected={metricKeys}
        onChange={setMetricKeys}
        errors={forField(errors, 'metricKeys')}
      />
      <QueryState isPending={tree.isPending} error={tree.error} what="org units" />
      <SelectField
        label="Org unit"
        hint="With a unit, the owner applies to it and every unit below it where each metric is reported. Without one, it sets each metric's default owner."
        value={orgUnitId}
        errors={forField(errors, 'orgUnitId')}
        options={[
          { value: '', label: 'All org units (metric default)' },
          ...units.map((n) => ({ value: n.id, label: `${n.name} (${levelName.get(n.levelId) ?? n.levelId})` })),
        ]}
        onChange={(e) => setOrgUnitId(e.target.value)}
      />
      {orgUnitId !== '' && (
        <div className="flex items-center gap-2">
          <input
            id="assign-include-items"
            type="checkbox"
            className="size-4"
            checked={includeItems}
            onChange={(e) => setIncludeItems(e.target.checked)}
          />
          <label htmlFor="assign-include-items" className="text-sm">
            Include tracked items
          </label>
        </div>
      )}
      <FormError messages={unclaimed(errors, ['ownerUserId', 'categoryIds', 'metricKeys', 'orgUnitId'])} />
      <FormActions
        submitLabel={owner === UNASSIGN ? 'Unassign owners' : 'Assign owners'}
        pending={assign.isPending}
        onCancel={close}
      />
    </form>
  )
}

export function ClosePage() {
  const fiscal = useFiscalYearStartMonth()
  const scorecards = useScorecards()
  const [params, setParams] = useSearchParams()
  const dueHeading = useRef<HTMLHeadingElement>(null)
  const [notice, setNotice] = useState({ text: '', ok: true })
  const [resets, setResets] = useState(0)

  const list = scorecards.data?.scorecards ?? []
  const requested = params.get('sc') ?? ''
  const sc = list.find((s) => s.id === requested)?.id ?? list[0]?.id
  const versions = useVersions(sc)
  const config = useCloseConfig(sc)
  const month = currentMonth(fiscal)
  const inForce = versionInForce(versions.data?.versions ?? [], month, '')
  const groups = inForce ? groupByCategory(inForce.content) : []
  const byMetric = new Map((config.data?.metrics ?? []).map((m) => [m.metricKey, m]))

  async function conflict() {
    await config.refetch()
    setResets((n) => n + 1)
    setNotice({
      text: 'Someone else changed the due dates while you were editing. The latest settings are shown; make your changes again and save.',
      ok: false,
    })
    dueHeading.current?.focus()
  }

  return (
    <section className="space-y-6">
      <h1 className="text-2xl font-semibold text-accent-deep">Close &amp; owners</h1>
      <p className="text-sm text-ink/80">
        Who enters each metric&apos;s monthly data, and when it is due. Enter data and the scorecard show these.
      </p>
      <p role="status" className={`flex min-h-5 items-start gap-2 text-sm font-medium ${notice.ok ? 'text-status-g' : 'text-ink'}`}>
        {!notice.ok && <AlertTriangle aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-status-y" />}
        {notice.text}
      </p>
      <QueryState isPending={scorecards.isPending} error={scorecards.error} what="scorecards" />
      {scorecards.data && list.length === 0 && <p>There are no scorecards yet.</p>}
      {sc && (
        <>
          <div className="max-w-sm">
            <label htmlFor="close-sc" className="block text-sm font-medium">
              Scorecard
            </label>
            <select
              id="close-sc"
              className="mt-1 block w-full rounded-md border border-ink/40 bg-white px-2 py-1.5 text-sm"
              value={sc}
              onChange={(e) => {
                setNotice({ text: '', ok: true })
                setParams({ sc: e.target.value })
              }}
            >
              {list.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
          </div>
          <QueryState isPending={versions.isPending} error={versions.error} what="the methodology" />
          <QueryState isPending={config.isPending} error={config.error} what="owners and due dates" />
          {versions.data && !inForce && (
            <p>No methodology version is published for this month. Publish one to set owners and due dates.</p>
          )}
          {inForce && config.data && (
            <>
              <section aria-labelledby="owners-h" className="space-y-3">
                <div className="flex flex-wrap items-end justify-between gap-3">
                  <h2 id="owners-h" className="text-lg font-semibold">
                    Owners
                  </h2>
                  <FormDialog
                    triggerLabel="Assign owners"
                    title="Assign owners"
                    description="Set or clear the owner of many metrics at once, by category and org unit."
                    wide
                  >
                    {(close) => (
                      <AssignOwnersForm
                        sc={sc}
                        groups={groups}
                        month={month}
                        close={close}
                        onAssigned={(text) => setNotice({ text, ok: true })}
                      />
                    )}
                  </FormDialog>
                </div>
                <GroupedTable
                  caption="Owner per metric"
                  columns={['Metric', 'Default owner', 'Overrides']}
                  groups={groups}
                  row={(m) => {
                    const c = byMetric.get(m.key)
                    const overrides = c?.subjectOwners.length ?? 0
                    const former = c?.subjectOwners.filter((s) => s.owner.state === 'former').length ?? 0
                    return (
                      <tr key={m.key} className="border-b border-ink/10">
                        <th scope="row" className="py-2 pr-4 font-medium">
                          {m.name}
                        </th>
                        <td className="py-2 pr-4">
                          <OwnerName owner={c?.owner} />
                        </td>
                        <td className="py-2">
                          {overrides === 0 ? 'None' : overrides}
                          {former > 0 && <span className="ml-1 italic text-ink/80">({former} former {former === 1 ? 'member' : 'members'})</span>}
                        </td>
                      </tr>
                    )
                  }}
                />
              </section>
              <section aria-labelledby="due-h" className="space-y-3">
                <h2 id="due-h" ref={dueHeading} tabIndex={-1} className="text-lg font-semibold">
                  Due dates
                </h2>
                <DueDatesForm
                  key={`${sc}:${resets}`}
                  sc={sc}
                  config={config.data}
                  groups={groups}
                  onSaved={(text) => setNotice({ text, ok: true })}
                  onConflict={() => void conflict()}
                />
              </section>
            </>
          )}
        </>
      )}
    </section>
  )
}
