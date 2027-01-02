import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { Switch } from '../../components/Switch'
import { problemText } from '../../lib/http'
import { useNoticeMail, useSetNoticeMail } from '../questions/queries'
import { SettingsPage } from './SettingsPage'

/**
 * Settings, Notifications: whether the person is mailed what waits for them.
 * Every such mail links here (notify.SettingsPath).
 */
export function Notifications() {
  const q = useNoticeMail()
  const set = useSetNoticeMail()
  return (
    <SettingsPage label="Notifications" intro="How you hear of questions that wait for you and of how your job runs ended.">
      {q.isError && <Banner tone="err" title={problemText(q.error)} />}
      {q.isPending && <div className="muted">Loading</div>}
      {q.data && (
        <Card className="pad">
          <div className="field fit tight">
            <Switch label="Email me what waits for me" checked={q.data.on} disabled={set.isPending} onChange={(on) => set.mutate(on)} />
            <span className="hint">Only when Slack did not bring it to you. An email says who asks and links to the question, never what it says.</span>
            {set.isError && <span className="errmsg">{problemText(set.error)}</span>}
          </div>
        </Card>
      )}
    </SettingsPage>
  )
}
