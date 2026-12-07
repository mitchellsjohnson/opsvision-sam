import { Download } from 'lucide-react'
import { useState } from 'react'
import { useDownloadEntryTemplate } from '../../../api/queries'
import { FormError, SelectField, secondaryButton } from '../../admin/formUi'
import { XLSX_TYPE } from '../../admin/importModel'
import { downloadBlob } from '../../scorecard/exports'
import type { EditableMetric } from './entryImportModel'

/** Picks one of the metrics the person can edit and saves its sheet for the fiscal year. */
export function TemplateDownload({
  scorecardId,
  metrics,
  fiscalYear,
}: {
  scorecardId: string
  metrics: readonly EditableMetric[]
  fiscalYear: number
}) {
  const [metric, setMetric] = useState(metrics[0]?.key ?? '')
  const download = useDownloadEntryTemplate(scorecardId)

  return (
    <div className="space-y-2">
      <SelectField
        label="Metric"
        hint={`A sheet for FY${fiscalYear} with the subjects you can edit, filled in with what is saved.`}
        value={metric}
        onChange={(e) => setMetric(e.target.value)}
        options={metrics.map((m) => ({ value: m.key, label: m.name }))}
      />
      <button
        type="button"
        className={`${secondaryButton} inline-flex items-center gap-1.5`}
        disabled={download.isPending}
        onClick={() =>
          download.mutate(
            { metric, fiscalYear },
            { onSuccess: ({ blob, fileName }) => downloadBlob(fileName, XLSX_TYPE, blob) },
          )
        }
      >
        <Download aria-hidden="true" className="size-4" />
        {download.isPending ? 'Downloading…' : 'Download template'}
      </button>
      <FormError messages={download.error ? [`The sheet could not be downloaded. ${download.error.message}`] : []} />
    </div>
  )
}
