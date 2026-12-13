import { describe, expect, it } from 'vitest'
import { mentionedIds, withMention } from './mentions'

const ana = { userId: 'u1', name: 'Ana Reyes' }
const bo = { userId: 'u2', name: 'Bo Lin' }

describe('mentions', () => {
  it('appends a mention with a separator', () => {
    expect(withMention('', ana)).toBe('@Ana Reyes ')
    expect(withMention('Please check', ana)).toBe('Please check @Ana Reyes ')
    expect(withMention('Hi ', bo)).toBe('Hi @Bo Lin ')
  })
  it('keeps only members still named in the text, once', () => {
    expect(mentionedIds('Hi @Ana Reyes and @Ana Reyes', [ana, bo])).toEqual(['u1'])
    expect(mentionedIds('no one', [ana, bo])).toEqual([])
  })
})
