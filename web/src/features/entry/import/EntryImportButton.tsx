import * as Dialog from '@radix-ui/react-dialog'
import { CircleCheck, FileSpreadsheet, Info, LoaderCircle, TriangleAlert, X } from 'lucide-react'
import { useEffect, useId, useReducer, useRef, useState } from 'react'
import { ApiError } from '../../../api/errors'
import {
  useApplyEntryImport,
  useCreateEntryImport,
  useFiscalYearStartMonth,
  usePreviewEntryImport,
} from '../../../api/queries'
import { getConfig } from '../../../config'
import { parsePeriod, periodLabel as labelPeriod } from '../../../lib/period'
import { FieldMessages, FormError, primaryButton, secondaryButton } from '../../admin/formUi'
import { putWorkbook } from '../../admin/importModel'
import {
  applyLabel,
  canApply,
  importReducer,
  initialImportState,
  plural,
  previewAnnouncement,
  type EditableMetric,
  type ImportEvent,
  type ImportState,
} from './entryImportModel'
import { ImportPreview } from './ImportPreview'
import { TemplateDownload } from './TemplateDownload'

const MAX_BYTES = 20 * 1024 * 1024

export interface EntryImportButtonProps {
  scorecardId: string
  /** The month being entered, e.g. `2026-M07`. */
  period: string
  periodLabel: string
  /** The metrics the person can edit this month. */
  metrics: readonly EditableMetric[]
  /** Unsaved grid edits; apply waits for them, since the values it writes would make their save conflict. */
  unsavedCount: number
}

/** Opens the Excel import for the month. Hidden when the person can edit nothing. */
export function EntryImportButton(props: EntryImportButtonProps) {
  const [open, setOpen] = useState(false)
  if (props.metrics.length === 0) return null
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger asChild>
        <button
          type="button"
          className="inline-flex items-center gap-1.5 rounded-md border border-ink/30 bg-white px-3 py-2 text-sm font-medium hover:bg-cream"
        >
          <FileSpreadsheet aria-hidden="true" className="size-4" />
          Import from Excel
        </button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-ink/40" />
        <Dialog.Content className="fixed left-1/2 top-1/2 z-50 max-h-[90vh] w-[min(94vw,44rem)] -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-lg bg-white p-6 shadow-xl">
          <Dialog.Title className="pr-8 text-lg font-semibold text-accent-deep">Import from Excel</Dialog.Title>
          <Dialog.Description className="mt-1 text-sm text-ink/80">
            Only {props.periodLabel} is changed. Differences in other months are listed and never written.
          </Dialog.Description>
          {open && <ImportFlow {...props} onClose={() => setOpen(false)} />}
          <Dialog.Close asChild>
            <button type="button" aria-label="Close" className="absolute right-3 top-3 rounded-md p-1 hover:bg-cream">
              <X aria-hidden="true" className="size-5" />
            </button>
          </Dialog.Close>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

function liveText(s: ImportState, periodLabel: string): string {
  switch (s.step) {
    case 'uploading':
      return `Uploading ${s.fileName}…`
    case 'previewing':
      return `Reading ${s.fileName}…`
    case 'preview':
      return previewAnnouncement(s.preview)
    case 'applying':
      return `Applying changes to ${periodLabel}…`
    case 'applied':
      return `Applied: ${plural(s.applied.written, 'value', 'values')} written to ${periodLabel}.`
    default:
      return ''
  }
}

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : 'Something went wrong.'
}

function ImportFlow({
  scorecardId,
  period,
  periodLabel,
  metrics,
  unsavedCount,
  onClose,
}: EntryImportButtonProps & { onClose: () => void }) {
  const uid = useId()
  const [state, dispatch] = useReducer(importReducer, initialImportState)
  const [fileError, setFileError] = useState<string[]>([])
  const fiscalYearStartMonth = useFiscalYearStartMonth()
  const create = useCreateEntryImport(scorecardId)
  const previewImport = usePreviewEntryImport(scorecardId)
  const apply = useApplyEntryImport(scorecardId)
  const rootRef = useRef<HTMLDivElement>(null)
  const focusRef = useRef<HTMLHeadingElement>(null)
  // Each file or reset starts a new run; answers that arrive for an older run are dropped.
  const run = useRef(0)

  const labelOf = (p: string) => {
    const parsed = parsePeriod(p)
    return parsed ? labelPeriod(parsed, fiscalYearStartMonth) : p
  }

  useEffect(() => {
    if (state.step === 'preview' || state.step === 'applied') focusRef.current?.focus()
    if (state.step === 'failed') rootRef.current?.querySelector<HTMLElement>('[data-form-error]')?.focus()
  }, [state.step])

  function begin(): (e: ImportEvent) => void {
    const mine = ++run.current
    return (e) => {
      if (run.current === mine) dispatch(e)
    }
  }

  function reset() {
    run.current += 1
    dispatch({ type: 'reset' })
  }

  async function importFile(file: File) {
    if (!/\.xlsx$/i.test(file.name)) {
      setFileError(['Choose an Excel workbook (.xlsx).'])
      return
    }
    if (file.size > MAX_BYTES) {
      setFileError(['The file is larger than 20 MB.'])
      return
    }
    setFileError([])
    const send = begin()
    send({ type: 'file', fileName: file.name })
    try {
      const created = await create.mutateAsync(file.name)
      // The URL is pre-signed: it is called as is, without the API token.
      await putWorkbook(new URL(created.uploadUrl, getConfig().apiUrl).toString(), file)
      send({ type: 'uploaded', importId: created.importId })
      send({ type: 'previewed', preview: await previewImport.mutateAsync({ id: created.importId, period }) })
    } catch (err) {
      send({ type: 'failed', message: messageOf(err) })
    }
  }

  async function doApply() {
    if (state.step !== 'preview') return
    const { importId, preview } = state
    const send = begin()
    send({ type: 'apply' })
    try {
      send({ type: 'applied', applied: await apply.mutateAsync({ id: importId, planId: preview.planId }) })
    } catch (err) {
      if (err instanceof ApiError && err.code === 'preview_out_of_date') {
        send({ type: 'stale' })
        try {
          send({ type: 'previewed', preview: await previewImport.mutateAsync({ id: importId, period }) })
        } catch (again) {
          send({ type: 'failed', message: messageOf(again) })
        }
      } else if (err instanceof ApiError && err.code === 'already_applied') {
        send({
          type: 'failed',
          message: 'This file was already applied. Choose it again to see whether anything is left to change.',
        })
      } else {
        send({ type: 'applyFailed', message: `Nothing was applied. ${messageOf(err)}` })
      }
    }
  }

  const fileInputId = `${uid}-file`
  const blockedId = `${uid}-blocked`
  const status = liveText(state, periodLabel)

  return (
    <div ref={rootRef} className="mt-4 space-y-4">
      <p role="status" className="flex min-h-5 items-center gap-2 text-sm font-medium">
        {(state.step === 'uploading' || state.step === 'previewing' || state.step === 'applying') && (
          <LoaderCircle aria-hidden="true" className="size-4 shrink-0 motion-safe:animate-spin" />
        )}
        {/* The preview and the result say this visibly in their own headings. */}
        <span className={state.step === 'preview' || state.step === 'applied' ? 'sr-only' : undefined}>{status}</span>
      </p>

      {(state.step === 'choose' || state.step === 'failed') && (
        <>
          {state.step === 'failed' && (
            <FormError
              messages={[state.fileName ? `${state.fileName} could not be imported. ${state.message}` : state.message]}
            />
          )}
          <section aria-labelledby={`${uid}-template`} className="space-y-2">
            <h3 id={`${uid}-template`} className="font-semibold">
              Download a sheet to fill in
            </h3>
            <TemplateDownload
              scorecardId={scorecardId}
              metrics={metrics}
              fiscalYear={parsePeriod(period)?.fy ?? 0}
            />
          </section>
          <section aria-labelledby={`${uid}-upload`} className="space-y-2">
            <h3 id={`${uid}-upload`} className="font-semibold">
              Upload a filled-in file
            </h3>
            <p id={`${fileInputId}-hint`} className="text-sm text-ink/80">
              A sheet from Download template, or the scorecard workbook. Up to 20 MB.
            </p>
            <label htmlFor={fileInputId} className="block text-sm font-medium">
              Excel file (.xlsx)
            </label>
            <input
              id={fileInputId}
              type="file"
              accept=".xlsx"
              className="block max-w-full text-sm"
              aria-invalid={fileError.length > 0 ? true : undefined}
              aria-describedby={`${fileInputId}-hint${fileError.length > 0 ? ` ${fileInputId}-err` : ''}`}
              onChange={(e) => {
                const file = e.target.files?.[0]
                e.target.value = ''
                if (file) void importFile(file)
              }}
            />
            <FieldMessages id={`${fileInputId}-err`} errors={fileError} />
          </section>
        </>
      )}

      {(state.step === 'preview' || state.step === 'applying') && (
        <>
          <h3 ref={focusRef} tabIndex={-1} className="font-semibold">
            Preview of {state.fileName}
          </h3>
          {state.step === 'preview' && state.refreshed && (
            <p className="flex items-start gap-1.5 rounded-md border border-accent/50 bg-cream p-3 text-sm">
              <Info aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
              <span>
                Saved values or your access changed after the first preview, so the file was previewed again. Check
                the changes before you apply.
              </span>
            </p>
          )}
          {state.step === 'preview' && state.error && <FormError messages={[state.error]} />}
          <ImportPreview preview={state.preview} periodLabel={periodLabel} labelOf={labelOf} />
          {state.preview.counts.changes > 0 && unsavedCount > 0 && (
            <p
              id={blockedId}
              className="flex items-start gap-1.5 rounded-md border border-status-y bg-status-y-bg p-3 text-sm font-medium"
            >
              <TriangleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
              <span>
                Save or discard your {plural(unsavedCount, 'unsaved change', 'unsaved changes')} on this page before
                applying.
              </span>
            </p>
          )}
          <div className="flex flex-wrap justify-end gap-2">
            <button type="button" className={secondaryButton} onClick={reset} disabled={state.step === 'applying'}>
              Choose another file
            </button>
            {state.preview.counts.changes > 0 && (
              <button
                type="button"
                className={primaryButton}
                disabled={!canApply(state, unsavedCount)}
                aria-describedby={unsavedCount > 0 ? blockedId : undefined}
                onClick={() => void doApply()}
              >
                {state.step === 'applying' ? 'Applying…' : applyLabel(state.preview.counts.changes, periodLabel)}
              </button>
            )}
          </div>
        </>
      )}

      {state.step === 'applied' && (
        <>
          <h3 ref={focusRef} tabIndex={-1} className="flex items-center gap-1.5 font-semibold">
            <CircleCheck aria-hidden="true" className="size-5 shrink-0" />
            Applied: {plural(state.applied.written, 'value', 'values')} written to {periodLabel}
          </h3>
          <p className="text-sm text-ink/80">The grid now shows the imported values.</p>
          <div className="flex flex-wrap justify-end gap-2">
            <button type="button" className={secondaryButton} onClick={reset}>
              Import another file
            </button>
            <button type="button" className={primaryButton} onClick={onClose}>
              Back to the grid
            </button>
          </div>
        </>
      )}
    </div>
  )
}
