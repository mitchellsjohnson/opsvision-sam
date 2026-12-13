import { describe, expect, it } from 'vitest'
import type { components } from '../../api/schema'
import type { Column } from './columns'
import { sheetName, tableSheets, toApiCell, toApiSheets, workbookFileName } from './workbook'

type ViewRow = components['schemas']['ViewRow']

const col = (period: string, label: string): Column => ({ key: period, label, fullLabel: label, period, ytd: false })

function row(partial: Partial<ViewRow['cells'][number]>[]): ViewRow {
  return {
    metricKey: 'm',
    metricName: 'Defect rate',
    subjectId: 's',
    subjectName: 'Contoso Widgets',
    depth: 0,
    cells: partial.map((c) => ({
      metricKey: 'm', subjectId: 's', period: '2026-M10', ytd: false, value: null, display: '', status: '', naReason: '',
      components: {}, coverage: [], change: null, changeKind: '', target: null, versionId: '', ...c,
    })),
  } as unknown as ViewRow
}

describe('workbook helpers', () => {
  it('maps values to API cells: numbers stay numbers, empty is empty', () => {
    expect(toApiCell(3.5)).toEqual({ number: 3.5 })
    expect(toApiCell('=SUM(A1)')).toEqual({ text: '=SUM(A1)' })
    expect(toApiCell(null)).toEqual({})
    expect(toApiCell('')).toEqual({})
    expect(toApiCell(Number.NaN)).toEqual({})
  })

  it('makes sheet and file names Excel and file systems take', () => {
    expect(sheetName('a/b:c')).toBe('a-b-c')
    expect(sheetName('x'.repeat(40))).toHaveLength(31)
    expect(workbookFileName('A/B scorecard', '2026-M10')).toBe('A-B scorecard 2026-M10')
    expect(toApiSheets([{ name: 'T?', rows: [['a', 1]] }])).toEqual([{ name: 'T-', rows: [[{ text: 'a' }, { number: 1 }]] }])
  })

  it('writes the table with scope, filters, status labels and footnoted overrides', () => {
    const c = col('2026-M10', 'Oct')
    const r = row([
      { value: 4.2, display: '4.2%', status: 'R', override: { metricKey: 'm', subjectId: 's', period: '2026-M10', value: 4.2, status: 'R', by: 'Pat', at: '2026-11-03T00:00:00Z', reason: 'Late fix' } },
    ])
    const [sheet] = tableSheets({
      scorecardName: 'Main scorecard',
      period: '2026-M10',
      scopeLabel: 'All of Contoso Widgets',
      columns: [c, col('2026-M09', 'Sep')],
      rows: [{ category: 'Quality', row: r }],
      filters: ['Only off track'],
      emptyMetrics: ['Uptime'],
      overrides: [{ row: r, column: c, text: 'Overridden by Pat on 2026-11-03: Late fix' }],
      scale: [{ key: 'R', label: 'Red', rank: 3, color: '#B42318' } as components['schemas']['StatusLevel']],
      exportedOn: '2026-12-13',
    })
    expect(sheet!.name).toBe('Table')
    const rows = sheet!.rows
    expect(rows).toContainEqual(['Scope', 'All of Contoso Widgets'])
    expect(rows).toContainEqual(['Filters', 'Only off track'])
    expect(rows).toContainEqual(['Quality', 'Defect rate', 'Contoso Widgets', 4.2, 'Red †', null, null])
    const flat = rows.flat()
    expect(flat).toContain('Defect rate, Contoso Widgets, Oct: Overridden by Pat on 2026-11-03: Late fix')
    expect(flat).toContain('Uptime: no data in the periods shown')
  })
})
