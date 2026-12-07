import { Ban, CalendarX, CircleCheck, Info, PencilLine, TriangleAlert, type LucideIcon } from 'lucide-react'
import { useId } from 'react'
import { previewSections, type EntryImportPreview, type SectionKey } from './entryImportModel'

const ICON: Record<SectionKey, LucideIcon> = {
  changes: PencilLine,
  problems: TriangleAlert,
  skipped: Ban,
  otherMonths: CalendarX,
  unchanged: CircleCheck,
}

/** The preview's sections as wrapping lists, so a phone-width dialog never scrolls sideways. */
export function ImportPreview({
  preview,
  periodLabel,
  labelOf,
}: {
  preview: EntryImportPreview
  periodLabel: string
  labelOf: (period: string) => string
}) {
  const uid = useId()
  return (
    <div className="space-y-4">
      {previewSections(preview, periodLabel, labelOf).map((s) => {
        const Icon = s.key === 'changes' && s.lines.length === 0 && s.empty ? Info : ICON[s.key]
        const headingId = `${uid}-${s.key}`
        return (
          <section key={s.key} aria-labelledby={headingId} className="rounded-md border border-ink/20 p-3">
            <h4 id={headingId} className="font-semibold text-ink">
              {s.heading}
            </h4>
            <p className="mt-1 flex items-center gap-1.5 text-sm font-medium">
              <Icon aria-hidden="true" className="size-4 shrink-0" />
              <span>{s.summary}</span>
            </p>
            {s.empty && <p className="mt-1 text-sm text-ink/80">{s.empty}</p>}
            {s.lines.length > 0 && (
              <ul className="mt-2 space-y-2 text-sm">
                {s.lines.map((l) => (
                  <li key={l.id} className="break-words">
                    <span className="font-medium">{l.title}</span>
                    {l.when && <span className="text-ink/80">, {l.when}</span>}
                    {l.detail && <span className="block">{l.detail}</span>}
                    {l.origin && <span className="block text-xs text-ink/80">Cell {l.origin}</span>}
                  </li>
                ))}
              </ul>
            )}
            {s.truncated && <p className="mt-2 text-xs text-ink/80">{s.truncated}</p>}
          </section>
        )
      })}
    </div>
  )
}
