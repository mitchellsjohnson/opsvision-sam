import { useId, useState, type FormEvent } from 'react'
import {
  useDeleteSlackWebhook,
  usePutSlackWebhook,
  useSlackWebhook,
  useTestSlackWebhook,
  type SlackWebhookStatus,
} from '../../api/queries'
import { NO_ERRORS, errorsFrom, fieldError, forField, unclaimed, type FormErrors } from './adminModel'
import { FieldMessages, FormError, QueryState, inputClass, primaryButton, secondaryButton, useFocusOnError } from './formUi'

const HOOK_URL = /^https:\/\/hooks\.slack(-gov)?\.com\/services\/[A-Za-z0-9]+\/[A-Za-z0-9]+\/[A-Za-z0-9]+$/

function SlackSection({ saved }: { saved: SlackWebhookStatus }) {
  const put = usePutSlackWebhook()
  const del = useDeleteSlackWebhook()
  const test = useTestSlackWebhook()
  const { formRef, focusErrors } = useFocusOnError()
  const [url, setUrl] = useState('')
  const [errors, setErrors] = useState<FormErrors>(NO_ERRORS)
  const [notice, setNotice] = useState('')
  const id = useId()
  const urlErrors = forField(errors, 'webhookUrl')

  async function submit(e: FormEvent) {
    e.preventDefault()
    setNotice('')
    const value = url.trim()
    if (!HOOK_URL.test(value)) {
      setErrors(fieldError('webhookUrl', 'Enter a Slack incoming webhook URL, such as https://hooks.slack.com/services/T…/B…/….'))
      focusErrors()
      return
    }
    setErrors(NO_ERRORS)
    try {
      await put.mutateAsync(value)
      setUrl('')
      setNotice('Saved. Close reminders are also posted to Slack.')
    } catch (err) {
      setErrors(errorsFrom(err))
      focusErrors()
    }
  }

  async function remove() {
    setNotice('')
    setErrors(NO_ERRORS)
    try {
      await del.mutateAsync()
      setNotice('Removed. Close reminders go by email only.')
    } catch (err) {
      setErrors(errorsFrom(err))
    }
  }

  async function sendTest() {
    setNotice('')
    setErrors(NO_ERRORS)
    try {
      await test.mutateAsync()
      setNotice('Test message sent. Check the Slack channel.')
    } catch (err) {
      setErrors(errorsFrom(err))
    }
  }

  return (
    <section aria-labelledby={`${id}-h`} className="rounded-lg border border-ink/15 bg-white p-5">
      <h2 id={`${id}-h`} className="text-sm font-semibold">
        Slack
      </h2>
      <p className="mt-1 max-w-prose text-sm text-ink/80">
        Optional. Close reminders always go by email to each owner. Add a Slack incoming webhook and the same reminders
        are posted to its channel too.
      </p>

      <p className="mt-3 text-sm" data-testid="slack-status">
        {saved.configured ? (
          <>
            A webhook is saved: <span className="font-mono">{saved.host}/…{saved.last4}</span>. The URL is not shown
            again.
          </>
        ) : (
          'No webhook is saved. Reminders go by email only.'
        )}
      </p>

      <form ref={formRef} onSubmit={submit} noValidate className="mt-4 space-y-3">
        <div>
          <label htmlFor={`${id}-url`} className="block text-sm font-medium">
            {saved.configured ? 'Replace the webhook URL' : 'Webhook URL'}
          </label>
          <p id={`${id}-hint`} className="text-sm text-ink/80">
            From Slack: create an incoming webhook for a channel and paste its URL. It is stored encrypted.
          </p>
          <input
            id={`${id}-url`}
            type="password"
            value={url}
            autoComplete="off"
            spellCheck={false}
            maxLength={200}
            onChange={(e) => setUrl(e.target.value)}
            aria-invalid={urlErrors.length > 0 ? true : undefined}
            aria-describedby={`${id}-hint${urlErrors.length > 0 ? ` ${id}-url-err` : ''}`}
            className={`${inputClass} font-mono`}
          />
          <FieldMessages id={`${id}-url-err`} errors={urlErrors} />
        </div>
        <FormError messages={unclaimed(errors, ['webhookUrl'])} />
        <div className="flex flex-wrap items-center gap-3">
          <button type="submit" className={primaryButton} disabled={put.isPending}>
            {put.isPending ? 'Saving…' : 'Save webhook'}
          </button>
          {saved.configured && (
            <>
              <button type="button" className={secondaryButton} onClick={sendTest} disabled={test.isPending}>
                {test.isPending ? 'Sending…' : 'Send test message'}
              </button>
              <button type="button" className={secondaryButton} onClick={remove} disabled={del.isPending}>
                Remove webhook
              </button>
            </>
          )}
          <p role="status" className="text-sm font-medium text-status-g">
            {notice}
          </p>
        </div>
      </form>
    </section>
  )
}

/** Admin → Notifications: where close reminders go besides email. */
export function NotificationsAdminPage() {
  const webhook = useSlackWebhook()
  return (
    <section className="max-w-3xl space-y-4">
      <div>
        <p className="text-sm font-medium text-ink/80">Admin</p>
        <h1 className="text-2xl font-semibold text-accent-deep">Notifications</h1>
        <p className="mt-1 max-w-prose text-sm text-ink/80">
          Owners are reminded by email before, on, and after the due date of each number they still owe. A locked month
          sends no reminders.
        </p>
      </div>
      <QueryState isPending={webhook.isPending} error={webhook.error} what="notification settings" />
      {webhook.data && <SlackSection saved={webhook.data} />}
    </section>
  )
}
