import clsx from 'clsx'
import type { CSSProperties } from 'react'
import type { components } from '../../api/schema'
import type { StatusLevel } from '../../ui/status'
import { statusFill } from './charts/chartTheme'
import type { Column } from './columns'
import type { NounForms } from './logic/nouns'
import { cellReported } from './logic/statusAtScope'
import { cellKey } from './viewHelpers'

type ViewRow = components['schemas']['ViewRow']
type Cell = components['schemas']['Cell']

export interface SegmentBreakdownProps {
  children: ViewRow[]
  columns: Column[]
  selectedColumnKey: string
  scale: StatusLevel[]
  noun: NounForms
  onScope: (subjectId: string) => void
}

function findCell(row: ViewRow, key: string): Cell | undefined {
  return row.cells.find((c) => cellKey(c) === key)
}

function pillStyle(scale: StatusLevel[], status: string): CSSProperties {
  if (!status) return {}
  const fill = statusFill(scale, status)
  if (fill.tier === 'solid') {
    return { backgroundColor: fill.background, color: fill.letter }
  }
  const color = scale.find((s) => s.key === status)?.color ?? 'var(--color-ink)'
  const edge = fill.tier === 'outline' ? (fill.border ?? color) : `color-mix(in srgb, ${color} 28%, transparent)`
  return {
    backgroundColor: fill.background,
    color: fill.letter,
    boxShadow: `inset 0 0 0 1px ${edge}`,
  }
}

/**
 * Compact child × period matrix shown inside an Overview metric tile below the
 * company/scope trend chart (e.g. By segment for On Time and Quality, or By
 * product when scoped to a segment). Each cell shows the formatted value tinted
 * by status so leaders can scan every segment's monthly trajectory without
 * leaving Overview.
 */
export function SegmentBreakdown({
  children,
  columns,
  selectedColumnKey,
  scale,
  noun,
  onScope,
}: SegmentBreakdownProps) {
  if (children.length === 0 || columns.length === 0) return null
  const statusLabel = (key: string) => scale.find((s) => s.key === key)?.label ?? key
  const title = `By ${noun.one}`

  return (
    <div
      data-testid="segment-breakdown"
      className="mt-3 border-t border-ink/10 pt-2.5"
      onClick={(e) => e.stopPropagation()}
    >
      <div className="mb-1.5 flex items-baseline justify-between gap-2">
        <h4 className="text-xs font-semibold uppercase tracking-wide text-ink/70">{title}</h4>
        <span className="text-[11px] text-ink/65">Click a {noun.one} to drill in</span>
      </div>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[34rem] border-separate border-spacing-0 text-xs">
          <thead>
            <tr>
              <th
                scope="col"
                className="w-[150px] border-b border-ink/15 py-1 pr-2 text-left text-[11px] font-medium capitalize text-ink/70"
              >
                {noun.one}
              </th>
              {columns.map((col) => {
                const isSelected = col.key === selectedColumnKey
                return (
                  <th
                    key={col.key}
                    scope="col"
                    title={col.fullLabel}
                    className={clsx(
                      'border-b border-ink/15 px-0.5 py-1 text-center text-[11px] tabular-nums',
                      isSelected ? 'font-semibold text-accent-deep' : 'font-medium text-ink/70',
                    )}
                  >
                    {col.label}
                  </th>
                )
              })}
            </tr>
          </thead>
          <tbody>
            {children.map((row) => (
              <tr key={row.subjectId} className="hover:bg-ink/[0.03]">
                <th scope="row" className="border-b border-ink/10 py-1 pr-2 text-left font-medium">
                  <button
                    type="button"
                    className="max-w-[146px] truncate rounded text-left font-medium text-ink hover:text-accent-deep hover:underline focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-accent-deep"
                    title={`Scope dashboard to ${row.subjectName}`}
                    onClick={() => onScope(row.subjectId)}
                  >
                    {row.subjectName}
                  </button>
                </th>
                {columns.map((col) => {
                  const cell = findCell(row, col.key)
                  const reported = cellReported(cell)
                  const isSelected = col.key === selectedColumnKey
                  const display = reported ? (cell?.display ?? '') : ''
                  const status = reported ? (cell?.status ?? '') : ''
                  const titleText = reported
                    ? `${row.subjectName}, ${col.fullLabel}: ${display}${status ? ` (${statusLabel(status)})` : ''}`
                    : `${row.subjectName}, ${col.fullLabel}: ${cell?.naReason || 'No data'}`
                  return (
                    <td
                      key={col.key}
                      title={titleText}
                      className={clsx(
                        'border-b border-ink/10 px-0.5 py-1 text-center tabular-nums',
                        isSelected && 'bg-accent/10',
                      )}
                    >
                      {reported ? (
                        <span
                          className={clsx(
                            'inline-block min-w-[2.25rem] rounded px-1 py-0.5 text-[11px] leading-4',
                            isSelected ? 'font-semibold' : 'font-medium',
                            !status && 'text-ink/80',
                          )}
                          style={pillStyle(scale, status)}
                        >
                          {display || '—'}
                        </span>
                      ) : (
                        <span className="text-[11px] text-ink/40">—</span>
                      )}
                    </td>
                  )
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
