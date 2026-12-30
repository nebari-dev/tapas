import { useState } from 'react'
import type { Workspace } from '../../api'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { PartIcon } from '../../components/Section'
import { fieldErrors, problemText } from '../../lib/http'
import { useAppTools, useSetTools } from '../../lib/queries'
import { Field } from './LaunchFields'

/** Whether the app offers its own MCP tools in chat, and the path it serves them at; shown where apps may offer tools. */
export function ToolsRow({ ws, managed }: { ws: Workspace; managed: boolean }) {
  const set = useSetTools(ws.name)
  const [path, setPath] = useState<string | null>(null)
  if (!ws.toolsAvailable && !ws.toolsPath) return null
  const err = set.isError ? (fieldErrors(set.error).fields.path ?? problemText(set.error)) : undefined
  const cancel = () => {
    set.reset()
    setPath(null)
  }
  return (
    <>
      <dt>
        <PartIcon part="connectors" />
        Tools
      </dt>
      <dd>{ws.toolsPath ? <span className="mono">{ws.toolsPath}</span> : 'Off'}</dd>
      {!managed && (
        <dd className="size-change">
          {path !== null ? (
            <div className="stack">
              <Field
                label="Tools path"
                value={path}
                onChange={setPath}
                placeholder="/mcp"
                mono
                hint="Where the app serves MCP over HTTP. People who can open the app can then use its tools in chat. A tool not marked read only asks for approval first."
                error={err}
              />
              <div className="row">
                <Button variant="primary" disabled={set.isPending || path === '' || path === ws.toolsPath} onClick={() => set.mutate(path, { onSuccess: () => setPath(null) })}>
                  Save tools path
                </Button>
                <Button onClick={cancel}>Cancel</Button>
              </div>
            </div>
          ) : ws.toolsPath ? (
            <div className="stack">
              {err && <span className="errmsg">{err}</span>}
              <div className="row">
                <Button onClick={() => setPath(ws.toolsPath)}>Change tools path</Button>
                <Button disabled={set.isPending} onClick={() => set.mutate('')}>
                  Stop offering tools
                </Button>
              </div>
            </div>
          ) : (
            <Button onClick={() => setPath('')}>Offer tools</Button>
          )}
        </dd>
      )}
    </>
  )
}

/** The part of an app tool's name every tool of the app shares: its slug and the separator. */
function prefixOf(name: string) {
  const at = name.indexOf('__')
  return at < 0 ? '' : name.slice(0, at + 2)
}

/** The tools the app offers, as you get them in chat: each name agents call and whether it asks for approval first. */
export function ToolsCard({ ws }: { ws: Workspace }) {
  const running = ws.phase === 'Running'
  const tools = useAppTools(ws.name, ws.toolsPath, running)
  if (!ws.toolsPath) return null
  return (
    <Card className="pad">
      <div className="label">
        <PartIcon part="connectors" />
        Tools in chat
      </div>
      {!running ? (
        <p className="tight muted small">Start the app to see its tools.</p>
      ) : tools.isError ? (
        <p className="tight muted small">{problemText(tools.error)}</p>
      ) : tools.isPending ? (
        <p className="tight muted small">Asking the app for its tools.</p>
      ) : tools.data.length === 0 ? (
        <p className="tight muted small">The app lists no tools.</p>
      ) : (
        <div className="stack">
          <p className="tight muted small">
            Agents call each as <span className="mono con-tools-line">{prefixOf(tools.data[0].name)}</span> then its name.
          </p>
          <div className="atable-wrap">
          <table className="atable con-tools">
            <caption className="sr-only">Tools</caption>
            <thead>
              <tr>
                <th scope="col">Tool</th>
                <th scope="col">Approval</th>
              </tr>
            </thead>
            <tbody>
              {tools.data.map((t) => (
                <tr key={t.name}>
                  <th scope="row">
                    <div className="atable-name">
                      <span className="mono con-tools-line">{t.name.slice(prefixOf(t.name).length)}</span>
                      {t.description && <span className="faint small">{t.description}</span>}
                    </div>
                  </th>
                  <td>{t.readOnly ? <span className="chip ok">Read only</span> : <span className="chip warn">Asks first</span>}</td>
                </tr>
              ))}
            </tbody>
          </table>
          </div>
        </div>
      )}
    </Card>
  )
}
