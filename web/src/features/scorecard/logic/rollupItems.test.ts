import { describe, expect, it } from 'vitest'
import type { components } from '../../../api/schema'
import { evaluateStatusRule, hasItemRollupGroups, platformRollupAt } from './rollupItems'
import { statusAtScope } from './statusAtScope'

type StatusRule = components['schemas']['StatusRule']

const UPTIME_RULE: StatusRule = {
  type: 'bands',
  bands: [
    { status: 'G', op: '>=', value: 99.9 },
    { status: 'Y', op: '>', value: 99.8 },
    { status: 'R', op: '', value: 0 },
  ],
}

const SCALE = [
  { key: 'G', rank: 0 },
  { key: 'Y', rank: 1 },
  { key: 'R', rank: 2 },
]

function itemRow(
  group: string,
  period: string,
  value: number,
  status: string,
  components?: Record<string, number>,
) {
  return {
    itemRollupGroup: group,
    format: 'percent2',
    cells: [
      {
        period,
        ytd: false,
        value,
        status,
        naReason: '',
        components: components ?? {},
        rule: UPTIME_RULE,
      },
    ],
  }
}

describe('platformRollupAt', () => {
  it('returns null when no items belong to a rollup group', () => {
    const rows = [itemRow('', '2026-M11', 99.9, 'R')]
    expect(hasItemRollupGroups(rows)).toBe(false)
    expect(platformRollupAt(rows, '2026-M11', UPTIME_RULE, 'percent2')).toBeNull()
  })

  it('equally weights distinct rollup groups and excludes breakout-only items', () => {
    const rows = [
      // HDS (1 item)
      itemRow('HDS', '2026-M11', 100, 'G', { seconds_down: 0, seconds_in_period: 2592000 }),
      // IQ Cloud (combined US-1 + US-2)
      itemRow('IQ Cloud', '2026-M11', 100, 'G', { seconds_down: 0, seconds_in_period: 2592000 }),
      // Repo Cloud
      itemRow('Repo Cloud', '2026-M11', 100, 'G', { seconds_down: 0, seconds_in_period: 2592000 }),
      // Central (CDN + Portal as one unit)
      itemRow('Central', '2026-M11', 100, 'G', { seconds_down: 0, seconds_in_period: 2592000 }),
      itemRow('Central', '2026-M11', 100, 'G', { seconds_down: 0, seconds_in_period: 2592000 }),
      // Guide (API + Homepage as one unit)
      itemRow('Guide', '2026-M11', 100, 'G', { seconds_down: 0, seconds_in_period: 2592000 }),
      itemRow('Guide', '2026-M11', 100, 'G', { seconds_down: 0, seconds_in_period: 2592000 }),
      // Private cloud (breakout only — must NOT turn platform Red)
      itemRow('', '2026-M11', 99.9, 'R', { seconds_down: 2592, seconds_in_period: 2592000 }),
    ]

    const rollup = platformRollupAt(rows, '2026-M11', UPTIME_RULE, 'percent2')
    expect(rollup).not.toBeNull()
    expect(rollup!.groupCount).toBe(5)
    expect(rollup!.value).toBeCloseTo(100, 4)
    expect(rollup!.display).toBe('100.00%')
    expect(rollup!.status).toBe('G')

    const at = statusAtScope({
      scope: { cells: [] },
      children: rows,
      columnKey: '2026-M11',
      scale: SCALE,
      noun: 'services',
    })
    expect(at.status).toBe('G')
    expect(at.display).toBe('100.00%')
    expect(at.caption).toBe('5 platform units')
  })

  it('blends items sharing a rollup group by summing downtime over total seconds', () => {
    const secs = 2678400
    const down1 = Math.round(secs * (1 - 0.9964))
    const rows = [
      itemRow('IQ Cloud', '2026-M08', 99.64, 'R', { seconds_down: down1, seconds_in_period: secs }),
      itemRow('IQ Cloud', '2026-M08', 100.0, 'G', { seconds_down: 0, seconds_in_period: secs }),
    ]
    const rollup = platformRollupAt(rows, '2026-M08', UPTIME_RULE, 'percent2')
    expect(rollup).not.toBeNull()
    expect(rollup!.groupCount).toBe(1)
    expect(rollup!.value).toBeCloseTo(99.82, 2)
    expect(rollup!.display).toBe('99.82%')
    expect(rollup!.status).toBe('Y')
  })

  it('evaluates band and scale rules cleanly', () => {
    expect(evaluateStatusRule(99.9, UPTIME_RULE)).toBe('G')
    expect(evaluateStatusRule(99.85, UPTIME_RULE)).toBe('Y')
    expect(evaluateStatusRule(99.8, UPTIME_RULE)).toBe('R')
  })
})
