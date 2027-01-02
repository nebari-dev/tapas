import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { Switch } from '../../components/Switch'
import { problemText } from '../../lib/http'
import { useNoticeSettings, useSetNoticeSettings } from '../questions/queries'
import { SettingsPage } from './SettingsPage'

/**
 * Settings, Notifications: what the person is told by mail and in Slack.
 * Every notice mail links here (notify.SettingsPath).
 */
export function Notifications() {
  const q = useNoticeSettings()
  const set = useSetNoticeSettings()
  return (
    <SettingsPage label="Notifications" intro="How you hear of questions that wait for you and of how your job runs ended.">
      {q.isError && <Banner tone="err" title={problemText(q.error)} />}
      {q.isPending && <div className="muted">Loading</div>}
      {q.data && (
        <Card className="pad stack">
          <div className="field fit tight">
            <Switch label="Email me what waits for me" checked={q.data.mail} disabled={set.isPending} onChange={(mail) => set.mutate({ ...q.data, mail })} />
            <span className="hint">Only when Slack did not bring it to you. An email says who asks and links to the question, never what it says.</span>
          </div>
          <div className="field fit tight">
            <Switch label="Tell me in Slack how my job runs ended" checked={q.data.slackRuns} disabled={set.isPending} onChange={(slackRuns) => set.mutate({ ...q.data, slackRuns })} />
            <span className="hint">When you connected Slack. Questions that wait for your answer come either way. Switched off, runs come by email if that is on.</span>
          </div>
          {set.isError && <span className="errmsg">{problemText(set.error)}</span>}
        </Card>
      )}
    </SettingsPage>
  )
}
