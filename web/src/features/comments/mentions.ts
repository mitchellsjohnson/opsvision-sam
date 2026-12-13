import type { CommentMember } from '../../api/queries'

/** The user IDs of the members whose "@Name" still appears in the text. */
export function mentionedIds(text: string, picked: readonly CommentMember[]): string[] {
  const ids = new Set<string>()
  for (const m of picked) if (text.includes(`@${m.name}`)) ids.add(m.userId)
  return [...ids]
}

/** Appends "@Name " to the text, separated by a space when needed. */
export function withMention(text: string, member: CommentMember): string {
  const sep = text === '' || /\s$/.test(text) ? '' : ' '
  return `${text}${sep}@${member.name} `
}
