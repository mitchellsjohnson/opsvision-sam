import { useMemo } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'
import { skipToken, useQuery } from '@tanstack/react-query'
import clsx from 'clsx'
import { LayoutDashboard } from 'lucide-react'
import type { ReactNode } from 'react'
import { keys, useItemKinds, useMe, useMetricSummaries, useOrgLevels, useOrgUnits, useReportSummary, useVersions, useView } from '../../api/queries'
import type { components } from '../../api/schema'
import { lastMonth, monthLabel, monthsOf, parent, parsePeriod, periodLabel, type Period } from '../../lib/period'
import { StatusChip } from '../../ui/status'
import { usePeriodState } from '../../shell/usePeriodState'
import { attributionAvailable, neededFor, summaryDisplay } from '../rca/rcaState'
import { WhyButton } from '../rca/WhyButton'
import { useWhyCard } from '../rca/WhyCardProvider'
import { buildTrendColumns, shortLabel, type Column } from './columns'
import { defaultStatusScale, MOVE_CLASS } from './charts/chartTheme'
import { MetricChart } from './charts/MetricChart'
import { formatMoneyCompact, overPlanPhrase } from './charts/moneyPlan'
import { buildPoints, halfChange, headerChange } from './charts/points'
import { multiSeriesHeader, noTotalNote } from './charts/seriesLayout'
import { versionBoundaries } from './charts/versionMarkers'
import { LAYOUT_BUTTON } from './CustomizeBar'
import { focusReturnRef } from './focusTrigger'
import { ItemSummaryTile } from './ItemSummaryTile'
import { LayoutGrid } from './LayoutGrid'
import { NotReportedCard } from './NotReportedCard'
import { SectionHeader } from './SectionHeader'
import { SegmentBreakdown } from './SegmentBreakdown'
import { TileFrame } from './TileFrame'
import { ITEM_PARAM } from './logic/itemGrid'
import { countNoun, nounForms, type NounForms } from './logic/nouns'
import {
  absentItemMetrics,
  itemRowsOf,
  metricStandings,
  type MetricStanding,
} from './logic/standings'
import { columnUnit, thresholdText } from './logic/statusText'
import { cellReported, type StatusScaleEntry } from './logic/statusAtScope'
import { cellKey, filterActiveMetrics, groupRows, ratioParts } from './viewHelpers'
import { useScorecardViewRequest } from './viewRequest'
import { StatusBoard } from './StatusBoard'
import { buildBoardRow, listedState, stateDisplay } from './logic/statusBoard'

type Schemas = components['schemas']
type ViewRow = Schemas['ViewRow']
type Cell = Schemas['Cell']
type Frequency = Schemas['Frequency']
type ItemKind = Schemas['ItemKind']

/** Asks for the item kinds while the view has item rows, so captions can name them. */
function ItemKindsLoader() {
  useItemKinds()
  return null
}

const MEASURED: Record<Frequency, string> = {
  monthly: 'monthly',
  quarterly: 'quarterly',
  biannual: 'twice a year',
  annual: 'yearly',
}

/** Stands in for the scope row of a metric that has none: no cells. */
function emptyScope(head: ViewRow): ViewRow {
  return { ...head, subjectId: '', subjectName: '', cells: [] }
}

function scopeCell(row: ViewRow | null, columnKey: string): Cell | undefined {
  return row?.cells.find((c) => cellKey(c) === columnKey)
}

function Bone({ className }: { className: string }) {
  return <div data-skeleton="" className={clsx('rounded bg-ink/[0.06]', className)} />
}

/** Widgets at their final size while the one Overview request loads. */
function PageSkeleton() {
  const card = 'rounded-lg border border-ink/20 bg-white p-4'
  return (
    <div aria-busy="true" className="mt-6 grid grid-cols-[minmax(0,1fr)] gap-4 sm:grid-cols-2">
      <p role="status" className="sr-only">
        Loading overview
      </p>
      <div aria-hidden="true" className={clsx(card, 'sm:col-span-2')}>
        <Bone className="h-5 w-40" />
        <Bone className="mt-3 h-48 w-full" />
      </div>
      <div aria-hidden="true" className="border-b border-ink/15 pb-1.5 pt-2 sm:col-span-2">
        <Bone className="h-5 w-32" />
      </div>
      {[0, 1].map((i) => (
        <div key={i} aria-hidden="true" className={card}>
          <Bone className="h-5 w-48" />
          <Bone className="mt-1 h-3 w-40" />
          <Bone className="mt-3 h-8 w-28" />
          <Bone className="mt-2 h-[120px] w-full" />
          <Bone className="mt-1 h-[18px] w-full" />
        </div>
      ))}
    </div>
  )
}

const TITLE = 'text-[28px] font-semibold leading-9 text-accent-deep'

/** The page title row; while loading, the title is drawn but the h1 waits for content, so heading navigation never lands on an empty page. */
function OverviewHeader({ parts, actions, loading = false }: { parts: string[]; actions: ReactNode; loading?: boolean }) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
      <div className="min-w-0">
        {loading ? (
          <p aria-hidden="true" className={TITLE}>
            Overview
          </p>
        ) : (
          <h1 className={TITLE}>Overview</h1>
        )}
        <p className="mt-0.5 text-sm text-ink/80">{parts.join(' · ')}</p>
      </div>
      {actions}
    </div>
  )
}

/** Remembers the control that opened the dialog, so focus goes back to it on close. */
function rememberTrigger(trigger: HTMLElement) {
  focusReturnRef.current = trigger
}

/** The month after `p` closes. */
function monthAfter(p: Period): Period {
  const last = lastMonth(p)
  return last.index < 12 ? { ...last, index: last.index + 1 } : { ...last, fy: last.fy + 1, index: 1 }
}

const shortMonth = (month: Period, fy: number) => monthLabel(month, fy).split(' ')[0] ?? ''

/** `Latest: Q3 FY2026 (Jul–Sep) · Q4 due by Jan`: a coarse metric's counted period and the one due next (§5.5). */
function coarseContext(counted: Column, fy: number): string {
  const p = parsePeriod(counted.period)
  if (!p) return counted.fullLabel
  const months = monthsOf(p)
  const span = `${shortMonth(months[0]!, fy)}–${shortMonth(months[months.length - 1]!, fy)}`
  const next = parent(monthAfter(p), p.grain)
  return `Latest: ${counted.fullLabel} (${span}) · ${shortLabel(next, fy)} due by ${shortMonth(monthAfter(next), fy)}`
}

/** The last column with a value in `row`, for a metric that stopped reporting. */
function lastValued(row: ViewRow | null, columns: Column[]): { index: number; cell: Cell } | null {
  for (let i = columns.length - 1; i >= 0; i--) {
    const c = scopeCell(row, columns[i]!.key)
    if (c && c.value !== null && c.naReason === '') return { index: i, cell: c }
  }
  return null
}

export function OverviewPage() {
  const { sc } = useParams()
  const scorecardId = sc ?? ''
  const [period, updatePeriod] = usePeriodState()
  const [params, setParams] = useSearchParams()
  const me = useMe()
  const orgUnits = useOrgUnits()
  const orgLevels = useOrgLevels()
  const versions = useVersions(scorecardId)
  // Read only: `ItemKindsLoader` asks for them while the view has item rows.
  const itemKinds = useQuery<ItemKind[]>({ queryKey: keys.itemKinds, queryFn: skipToken }).data
  const fy = period.fiscalYearStartMonth
  const scale: StatusScaleEntry[] = useMemo(
    () => (me.data?.tenant?.statusScale?.map((s) => ({ key: s.key, rank: s.rank })) ?? defaultStatusScale().map((s) => ({ key: s.key, rank: s.rank }))),
    [me.data?.tenant?.statusScale],
  )
  const statusColors = me.data?.tenant?.statusScale ?? defaultStatusScale()
  const statusLabel = (key: string) => statusColors.find((s) => s.key === key)?.label
  const companyName = me.data?.tenant?.name ?? 'Company'
  const canEnter = me.data?.role === 'admin' || me.data?.role === 'contributor'

  const trendColumns = useMemo(() => buildTrendColumns(period.period, fy), [period.period, fy])
  const selectedColumn = trendColumns[trendColumns.length - 1]
  const { request, ready } = useScorecardViewRequest()
  const view = useView(ready ? scorecardId : undefined, request)

  const parsed = parsePeriod(period.period)
  const why = useWhyCard()
  const role = me.data?.role ?? 'viewer'
  // Exec summaries belong to the single top-level unit; the company scope is no scope, or that unit.
  const roots = orgUnits.data?.units.filter((u) => u.parentId === '') ?? []
  const company = roots.length === 1 ? roots[0] : undefined
  const companyScope = period.scope === '' || period.scope === company?.id
  const monthReportSummary = useReportSummary(
    scorecardId || undefined,
    period.period,
    companyScope && parsed?.grain === 'month',
  )
  // Item metrics have no company row, so their summary state comes from the month's list (live months only).
  const listPeriod =
    companyScope && !period.restate && parsed?.grain === 'month' && view.data?.rows.some((r) => r.subjectKind === 'item') ? period.period : ''
  const listed = useMetricSummaries(scorecardId, { period: listPeriod, state: 'all' })
  const listedByMetric = new Map((listed.data?.pages.flatMap((p) => p.items) ?? []).map((s) => [s.metricKey, s]))
  const headerParts = [
    parsed ? periodLabel(parsed, fy) : period.period,
    period.ytd && parsed?.grain === 'month' ? `year to date through ${monthLabel(parsed, fy).split(' ')[0]}` : null,
    period.scope
      ? (orgUnits.data?.units.find((u) => u.id === period.scope)?.name ?? 'Selected unit')
      : `All of ${companyName}`,
  ].filter(Boolean)

  const ytdCellFor = (row: ViewRow): Cell | undefined => row.cells.find((c) => c.ytd && c.display !== '')

  if (view.isPending || view.isError) {
    return (
      <div>
        <OverviewHeader
          parts={headerParts as string[]}
          loading={view.isPending}
          actions={
            <button type="button" className={LAYOUT_BUTTON} disabled>
              <LayoutDashboard aria-hidden size={16} />
              Customize layout
            </button>
          }
        />
        {view.isError ? (
          <div role="alert" className="mt-6 rounded-md border border-status-r bg-status-r-bg p-4 text-sm">
            Could not load the overview: {view.error.message}
          </div>
        ) : (
          <PageSkeleton />
        )}
      </div>
    )
  }

  const activeView = filterActiveMetrics(view.data, selectedColumn?.key ?? period.period)
  const groups = groupRows(activeView)
  const { metrics } = metricStandings({
    view: activeView,
    period: period.period,
    fy,
    scale,
    versions: versions.data?.versions,
    itemKinds,
    orgLevels: orgLevels.data ?? [],
  })
  const hasItems = metrics.some((m) => m.isItems && m.kindId)

  const byRank = [...statusColors].sort((a, b) => a.rank - b.rank)
  const bestKey = byRank[0]?.key ?? ''
  const absent = absentItemMetrics(activeView, versions.data?.versions, selectedColumn, metrics)

  /** The metric's exec summary state at company scope: its company cell's, or for an item metric with no company row, the list's. */
  const summaryOf = (m: MetricStanding) => {
    if (!companyScope) return undefined
    return m.scope ? m.cell?.summary : m.isItems ? listedState(listedByMetric.get(m.key)) : undefined
  }
  /** A coarse metric's counted period that another month's publication needs: `Jun 2026`. */
  const neededOf = (m: MetricStanding) => neededFor(m.status?.counted.period ?? '', period.period, fy)
  const displayOf = (m: MetricStanding) => {
    if (!companyScope) return null
    return m.scope && m.cell ? summaryDisplay(m.cell, role, neededOf(m)) : stateDisplay(summaryOf(m), role, neededOf(m))
  }
  /** Opens the metric's Why card for a period (the counted one by default): the company's at company scope, else the scope's. */
  const openWhy = (m: MetricStanding, el: HTMLElement, periodKey = m.status?.counted.period ?? period.period) => {
    const subject = m.scope?.subjectId ?? (companyScope ? company?.id : period.scope)
    if (!subject) return
    const title = companyScope ? `${m.scope?.subjectName ?? company?.name ?? companyName} · ${m.head.metricName}` : undefined
    why.open({ metric: m.head.metricKey, subject, period: periodKey }, el, title ? { title } : undefined)
  }

  const boardRows = metrics.map((m) => {
    const { category, key, scope, head, children, noun, coarse } = m
    const row = buildBoardRow({
      key,
      category,
      scope,
      head,
      children,
      noun,
      columns: trendColumns,
      scale,
      fyStart: fy,
      frequency: head.frequency,
      coarse,
    })
    const listedSummary = scope ? undefined : summaryOf(m)
    const needed = neededOf(m)
    return { ...row, ...(listedSummary && { summary: listedSummary }), ...(needed && { neededFor: needed }) }
  })

  const ribbonLabel =
    parsed?.grain === 'quarter'
      ? '8-quarter status'
      : parsed?.grain === 'half'
        ? '4-half status'
        : parsed?.grain === 'year'
          ? '3-year status'
          : '12-month status'

  const windowText = `No reports in the last ${trendColumns.length} ${columnUnit(selectedColumn, trendColumns.length)}`
  const categoryName = (id: string) => activeView.categories.find((c) => c.id === id)?.name ?? ''
  const unreported = [
    ...metrics.flatMap(({ category, key, head, status }) =>
      status?.notReported ? [{ key, name: head.metricName, why: status.notReported.text, category: category.name }] : [],
    ),
    ...absent.map((m) => ({ key: m.key, name: m.name, why: windowText, category: categoryName(m.categoryId) })),
  ]
  const quiet = metrics.flatMap(({ status }) => (status?.quiet ? [status.quiet] : []))
  const selectedLabel = parsed ? periodLabel(parsed, fy) : period.period

  const openFocus = (metricKey: string, trigger: HTMLElement) => {
    rememberTrigger(trigger)
    const next = new URLSearchParams(params)
    next.set('focus', metricKey)
    next.delete(ITEM_PARAM)
    setParams(next)
  }

  const metricsByCategory: Record<string, { key: string }[]> = {}
  const metricCategories: Record<string, string> = {}
  const itemLabels: Record<string, string> = {
    'widget:summary': 'Summary',
    'widget:unreported': 'Not reported',
  }
  for (const g of groups) {
    metricsByCategory[g.id] = g.metrics.map((m) => ({ key: m.key }))
    itemLabels[`section:${g.id}`] = g.name
    for (const m of g.metrics) {
      const meta = metrics.find((x) => x.key === m.key)
      itemLabels[`metric:${m.key}`] = meta?.head.metricName ?? m.name
      metricCategories[m.key] = g.name
    }
  }

  /** The tile's threshold and direction line (§3.5), with how many children have their own target. */
  const thresholdOf = (m: MetricStanding, noun: NounForms): string => {
    const { head, children, rule } = m
    if (!rule) return ''
    const ownTargets = (rule.perSubject ?? []).flatMap((p) => {
      const band = p.bands.find((b) => b.status === bestKey && b.op !== '')
      return band ? [{ name: children.find((c) => c.subjectId === p.subjectId)?.subjectName ?? p.subjectId, value: band.value }] : []
    })
    return thresholdText(rule, {
      format: head.format,
      direction: head.direction,
      chartKind: head.chartKind,
      frequency: head.frequency,
      statusLabel,
      perSubject: ownTargets,
      noun,
      surface: 'tile',
    })
  }

  const openItem = (metricKey: string, itemId: string, trigger: HTMLElement) => {
    rememberTrigger(trigger)
    const next = new URLSearchParams(params)
    next.set('focus', metricKey)
    next.set(ITEM_PARAM, itemId)
    setParams(next)
  }

  /** An item tile's footer state: the company's summary, with the Exec summaries view for an admin to write a missing one. */
  const itemStanding = (m: MetricStanding) => {
    const display = displayOf(m)
    if (!display) return null
    const href = `/scorecards/${scorecardId}/exec-summaries?${new URLSearchParams({ period: period.period, why: m.key })}`
    return { display, href, onOpen: (el: HTMLElement) => openWhy(m, el) }
  }

  const renderMetricCard = (metricKey: string) => {
    const meta = metrics.find((m) => m.key === metricKey)
    const shownStatus = meta?.status?.status ?? ''
    if (!meta) return null
    const { key, scope, head, children, noun, columns, status, cell } = meta
    const columnKey = status?.counted.key ?? ''
    const scopeReported = cellReported(cell)
    const reportedChildren = children.filter((ch) => cellReported(scopeCell(ch, columnKey)))
    const chartChildren = !scopeReported && reportedChildren.length > 0
    const levelName = orgLevels.data?.find((l) => l.depth === (children[0]?.depth ?? -1))?.name
    // Several lines and no company value anywhere in the window: a metric with no company total (§7.6).
    const seriesNoun = noun.many
    const noTotal = chartChildren && reportedChildren.length > 1 && !columns.some((c) => cellReported(scopeCell(scope, c.key)))
    const chartRow = scope ?? emptyScope(head)
    const chartRows = chartChildren ? reportedChildren : [chartRow]
    // Twice-yearly and yearly tiles show period cards (§5.2), which already say which period counts and which is due.
    const cards = meta.coarse.length > 0 && columns.length <= 3 && chartRows.length === 1
    const scopeNote = noTotal
      ? noTotalNote(reportedChildren.length, seriesNoun, head.definition ?? '')
      : chartChildren && scope
        ? `Company total not reported; ${countNoun(reportedChildren.length, noun)} reported`
        : shownStatus && status && meta.coarse.length > 0
          ? [...(cards ? [] : [coarseContext(status.counted, fy)]), ...status.caption.split(' · ').slice(1)].join(' · ') || undefined
          : (shownStatus && status?.caption) || undefined
    const worstSeries =
      chartRows.length > 1 ? multiSeriesHeader(chartRows, columnKey, statusColors, (k) => statusLabel(k) ?? k, seriesNoun) : null
    const ytdCell = scope ? ytdCellFor(scope) : undefined
    const ytdDisplay = ytdCell?.display ? `YTD ${ytdCell.display}` : null
    const moneyPlan = head.chartKind === 'money_plan'
    // `$12.7M spent of $12.2M planned · over plan in 12 of the last 12 months`, when the formula is a ratio of
    // the cell's two measures (§6); the framed chart leaves its own over-plan line to this one.
    const version = versions.data?.versions.find((v) => v.id === (cell?.versionId || view.data.versionByPeriod[columnKey]))
    const parts = moneyPlan && cell ? ratioParts(version?.content.metrics.find((x) => x.key === key)?.formula, cell.components) : null
    const unitOf = (measure: string) => version?.content.measures.find((x) => x.key === measure)?.unit ?? ''
    const planned = parts
      ? `${formatMoneyCompact(cell!.components[parts[0]]!, unitOf(parts[0]))} spent of ${formatMoneyCompact(cell!.components[parts[1]]!, unitOf(parts[1]))} planned`
      : null
    const moneyLine = moneyPlan
      ? [planned, overPlanPhrase(buildPoints(chartRow, columns, fy), columns)].filter(Boolean).join(' · ') || undefined
      : undefined
    const extras = ytdDisplay
    const context = [moneyLine, scopeNote].filter(Boolean).join(' · ') || undefined
    const threshold = thresholdOf(meta, noun)
    const kind = status?.notReported?.kind
    const state = kind === 'window' ? 'window' : kind === 'stopped' ? 'stopped' : 'normal'

    if (state === 'window') {
      const first = columns[0]
      const last = columns[columns.length - 1]
      const by = levelName ? `, by ${nounForms(levelName, 'unit').one}` : ''
      return (
        <TileFrame
          head={head}
          threshold={threshold}
          value={status?.notReported?.text ?? ''}
          context={`Nothing has been entered for ${first?.fullLabel ?? ''} – ${last?.fullLabel ?? ''}. Measured ${MEASURED[head.frequency]}${by}.`}
          footer={
            canEnter ? (
              <Link to={`/entry?period=${period.period}`} className="text-sm font-medium text-accent-deep hover:underline">
                Enter {selectedLabel} data ›
              </Link>
            ) : undefined
          }
          onExpand={(trigger) => openFocus(key, trigger)}
          state="window"
        >
          {null}
        </TileFrame>
      )
    }

    if (meta.isItems) {
      return (
        <ItemSummaryTile
          head={head}
          rows={itemRowsOf(meta, scale, fy)}
          columns={columns}
          scale={statusColors}
          direction={head.direction}
          noun={noun}
          rule={meta.rule}
          onExpand={(trigger) => openFocus(key, trigger)}
          onOpenItem={(itemId, trigger) => openItem(key, itemId, trigger)}
          summary={itemStanding(meta)}
        />
      )
    }

    let value: ReactNode
    if (state === 'stopped') {
      const last = lastValued(scope, columns)
      const after = last ? columns.slice(last.index + 1) : []
      value = (
        <>
          <span data-testid="header-value" className="text-[28px] font-semibold leading-9 tabular-nums">
            {last?.cell.display || '—'}
          </span>
          {last && <span className="text-sm">Last reported {columns[last.index]!.fullLabel}</span>}
          {after.length > 0 && (
            <span className="text-xs">
              · nothing for {after.length === 1 ? after[0]!.label : `${after[0]!.label}–${after[after.length - 1]!.label}`}
            </span>
          )}
        </>
      )
    } else if (worstSeries?.worst) {
      const worst = worstSeries.worst
      value = (
        <>
          <span className="text-xs text-ink/70">Worst</span>
          <span className="text-base font-semibold">{worst.name}</span>
          <span data-testid="header-value" className="text-[28px] font-semibold leading-9 tabular-nums">
            {worst.display}
          </span>
          {worst.status && (
            <span title={statusLabel(worst.status)}>
              <StatusChip status={worst.status} scale={statusColors} size="lg" />
            </span>
          )}
          {worstSeries.count && <span className="text-xs text-ink/70">{worstSeries.count}</span>}
        </>
      )
    } else {
      const change = halfChange(headerChange(chartRow, cell, fy), columnKey)
      value = (
        <>
          <span data-testid="header-value" className="text-[28px] font-semibold leading-9 tabular-nums">
            {cell?.display || '—'}
          </span>
          {moneyPlan && cell?.display && <span className="text-sm text-ink/80">of plan</span>}
          {shownStatus && (
            <span title={statusLabel(shownStatus)}>
              <StatusChip status={shownStatus} scale={statusColors} size="lg" />
            </span>
          )}
          {change && (
            <span
              data-testid="header-change"
              data-tone={change.move.tone}
              className={clsx('text-sm font-medium tabular-nums', MOVE_CLASS[change.move.tone])}
            >
              {change.move.arrow && <span aria-hidden="true">{change.move.arrow} </span>}
              {change.text}
            </span>
          )}
        </>
      )
    }

    const summaryShown = displayOf(meta)
    const attribution = scope && cell ? attributionAvailable(scope, cell, statusColors) : false
    const whyTrigger =
      summaryShown || attribution ? (
        <WhyButton
          summary={summaryShown ?? undefined}
          attribution={attribution}
          subjectName={companyScope ? head.metricName : (scope?.subjectName ?? head.metricName)}
          valueDisplay={cell?.display || worstSeries?.worst?.display || ''}
          periodLabel={status?.counted.fullLabel ?? selectedLabel}
          nameSubject
          onOpen={(el) => openWhy(meta, el)}
        />
      ) : undefined

    return (
      <TileFrame
        head={head}
        threshold={threshold}
        value={value}
        extras={state === 'normal' ? extras : undefined}
        context={context}
        why={whyTrigger}
        onExpand={(trigger) => openFocus(key, trigger)}
        state={state}
      >
        <MetricChart
          row={chartRow}
          chartRows={chartRows}
          columns={columns}
          currentColumnKey={columnKey}
          currentDisplay={cell?.display ?? ''}
          currentStatus={shownStatus}
          statusLabel={statusLabel}
          scale={statusColors}
          fiscalYearStartMonth={fy}
          framed
          markers={versionBoundaries(versions.data?.versions ?? [], columns, key, period.restate)}
          selectedPeriod={period.period}
        />
        {!chartChildren && children.length > 0 && (
          <SegmentBreakdown
            children={children}
            columns={columns}
            selectedColumnKey={columnKey}
            scale={statusColors}
            noun={noun}
            onScope={(subjectId) => updatePeriod({ scope: subjectId })}
          />
        )}
      </TileFrame>
    )
  }

  const summaryText = companyScope && parsed?.grain === 'month' ? (monthReportSummary.data?.text ?? '').trim() : ''
  const reportHref = `/scorecards/${scorecardId}/report?${new URLSearchParams({ period: period.period })}`

  const renderSummary = () => {
    if (boardRows.length === 0 && !summaryText) return null
    const isAdmin = role === 'admin'
    const headerAction =
      isAdmin && companyScope && parsed?.grain === 'month' ? (
        <Link to={reportHref} className="text-xs font-medium text-accent-deep hover:underline">
          {summaryText ? 'Edit summary ›' : 'Write summary ›'}
        </Link>
      ) : undefined
    const narrative = summaryText ? (
      <p data-testid="overview-summary-text" className="whitespace-pre-wrap text-sm leading-6 text-ink/90">
        {summaryText}
      </p>
    ) : isAdmin && companyScope && parsed?.grain === 'month' ? (
      <p className="text-sm text-ink/70">No executive summary written for {selectedLabel} yet.</p>
    ) : undefined

    return (
      <StatusBoard
        label="Summary"
        subtitle={`${selectedLabel} · ${ribbonLabel}`}
        headerAction={headerAction}
        narrative={narrative}
        columns={trendColumns}
        rows={boardRows}
        scale={statusColors}
        onOpen={openFocus}
        onWhy={(metricKey, periodKey, trigger) => {
          const m = metrics.find((x) => x.key === metricKey)
          if (m) openWhy(m, trigger, periodKey)
        }}
        isAdmin={isAdmin}
        categories={groups.map((g) => ({ id: g.id, name: g.name }))}
      />
    )
  }

  return (
    <div>
      {hasItems && <ItemKindsLoader />}
      <LayoutGrid
        renderHeaderActions={(button) => <OverviewHeader parts={headerParts as string[]} actions={button} />}
        scorecardId={scorecardId}
        categories={view.data.categories}
        metricsByCategory={metricsByCategory}
        isAdmin={me.data?.role === 'admin'}
        itemLabels={itemLabels}
        metricCategories={metricCategories}
        renderSummary={renderSummary}
        renderSection={(categoryId) => {
          const g = groups.find((x) => x.id === categoryId)
          if (!g || g.metrics.length === 0) return null
          return (
            <SectionHeader
              categoryId={g.id}
              name={g.name}
              rows={boardRows.filter((r) => r.category.id === g.id)}
              shown={boardRows.filter((r) => r.category.id === g.id).length}
              scale={statusColors}
            />
          )
        }}
        renderMetric={renderMetricCard}
        renderUnreported={() =>
          unreported.length > 0 || quiet.length > 0 ? (
            <NotReportedCard
              period={period.period}
              items={unreported}
              quiet={quiet.length > 0 ? `Reported less often and up to date: ${quiet.join(' · ')}.` : null}
              canEnter={canEnter}
            />
          ) : null
        }
      />
    </div>
  )
}
