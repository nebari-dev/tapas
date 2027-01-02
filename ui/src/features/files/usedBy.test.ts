import { describe, expect, it } from 'vitest'
import type { JobView, Workspace } from '../../api'
import { usedBy } from './usedBy'

const app = (displayName: string, w: Partial<Workspace>) => ({ name: displayName, displayName, file: '', command: '', ...w }) as Workspace
const job = (displayName: string, j: Partial<JobView>) => ({ name: displayName, displayName, source: '', ...j }) as JobView

const names = (path: string, apps: Workspace[], jobs: JobView[] = []) => usedBy(path, apps, jobs).map((u) => `${u.kind} ${u.name}`)

describe('usedBy', () => {
  it('names the app whose file or folder it is, or that is in it', () => {
    const apps = [app('Plots', { file: 'work/plots/app.py' }), app('Agent', { file: 'work/plots' })]
    expect(names('work/plots', apps)).toEqual(['app Plots', 'app Agent'])
    expect(names('work', apps)).toEqual(['app Plots', 'app Agent'])
    expect(names('work/plots/app.py', apps)).toEqual(['app Plots'])
  })

  it('leaves out what only looks alike or is beside it', () => {
    const apps = [app('Plots', { file: 'work/plots/app.py' })]
    for (const p of ['work/plot', 'work/plots-old', 'work/plots/tests', 'work/plots/app.pyc']) expect(names(p, apps)).toEqual([])
  })

  it('names an agent that works in it or was let into it', () => {
    const folders = { project: '~/projects/agent', grants: [{ mode: 'read', path: 'data/sales' }] } as Workspace['folders']
    const apps = [app('Agent', { folders })]
    expect(names('projects/agent', apps)).toEqual(['app Agent'])
    expect(names('data/sales', apps)).toEqual(['app Agent'])
    expect(names('data/other', apps)).toEqual([])
  })

  it('does not take the file of an app from Git for one of the home', () => {
    expect(names('dash', [app('Dash', { file: 'dash/app.py', source: { url: 'https://example.com/x.git' } as Workspace['source'] })])).toEqual([])
  })

  it('names a workflow by its file or a path in its command', () => {
    const jobs = [
      job('Notebook', { source: 'flows/nightly/run.ipynb' }),
      job('Relative', { command: 'python flows/nightly/run.py --out=results' }),
      job('Absolute', { command: 'cd "/home/user/flows/nightly" && ./go.sh' }),
      job('Tilde', { command: 'DATA=~/flows/nightly/in.csv python x.py' }),
      job('Other', { command: 'python /srv/flows/nightly/run.py' }),
    ]
    expect(names('flows/nightly', [], jobs)).toEqual(['workflow Notebook', 'workflow Relative', 'workflow Absolute', 'workflow Tilde'])
  })

  it("reads an app's command from the folder of its file", () => {
    const apps = [app('Clock', { file: 'clock/app.py', command: 'python app.py --config conf/dev.toml' })]
    expect(names('clock/conf', apps)).toEqual(['app Clock'])
    expect(names('conf', apps)).toEqual([])
  })
})
