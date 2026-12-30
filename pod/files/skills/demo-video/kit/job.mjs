#!/usr/bin/env node
// Runs make.mjs where a film can be drawn: as a job on the jobs-render
// template, which has the browser, the voice and ffmpeg. It waits for the
// job, prints what make.mjs said, and deletes the job.
//
//   job.mjs FOLDER draft|final
import { execFile } from 'node:child_process'
import { existsSync } from 'node:fs'
import { basename, join, resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { pathToFileURL } from 'node:url'
import { promisify } from 'node:util'

const LONGEST = '30m' // a run may take, the first install included

/** Calls the platform's API with javo-api; its answer as text. */
async function callApi(method, path, body) {
  const args = [method, path, ...(body ? [JSON.stringify(body)] : [])]
  try {
    return (await promisify(execFile)('javo-api', args, { maxBuffer: 64 << 20 })).stdout
  } catch (e) {
    throw new Error((e.stdout || e.message).trim())
  }
}

/** Runs make.mjs on folder as a job; whether it succeeded. onJob is told the job's name once there is one. */
export async function make(folder, mode, { api = callApi, say = console.log, wait = sleep, onJob = () => {} } = {}) {
  const name = `Video ${basename(folder).slice(0, 40)}`
  const create = (displayName) =>
    api('POST', '/api/jobs', {
      displayName,
      template: 'jobs-render',
      engine: 'command',
      command: `node '${join(import.meta.dirname, 'make.mjs')}'`,
      parameters: [
        { name: 'folder', type: 'string', default: folder },
        { name: 'mode', type: 'string', default: mode },
      ],
      run: { timeout: LONGEST },
      notify: { onFailure: false },
    })
  // The same name each time keeps the logs of one film in one folder; it is
  // taken while the film's last job is still being deleted.
  const job = JSON.parse(await create(name).catch(() => create(`${name} ${Date.now().toString(36)}`))).name
  onJob(job)
  try {
    const id = JSON.parse(await api('POST', `/api/jobs/${job}/run`, {})).id
    say('It is made in a job of its own. The first one installs its tools, which takes some minutes.')
    let run
    let missed = 0
    do {
      await wait(3000)
      try {
        run = JSON.parse(await api('GET', `/api/jobs/${job}`)).runs.find((r) => r.id === id)
        missed = 0
      } catch (e) {
        if (++missed === 10) throw e
      }
    } while (!run?.finishTime)
    say((await api('GET', `/api/jobs/${job}/runs/${id}/log`).catch((e) => `Its log cannot be read: ${e.message}`)).trim())
    if (run.outcome !== 'Succeeded') say(`The job ended as ${run.outcome}. ${run.message ?? ''}`.trim())
    return run.outcome === 'Succeeded'
  } finally {
    await api('DELETE', `/api/jobs/${job}`).catch((e) => say(`The job ${job} could not be deleted: ${e.message}`))
  }
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
  const [folder, mode] = [resolve(process.argv[2] ?? ''), process.argv[3]]
  if (!existsSync(join(folder, 'film.html')) || !['draft', 'final'].includes(mode)) {
    console.log('usage: job.mjs FOLDER draft|final, where FOLDER holds film.html')
    process.exit(2)
  }
  // Stopped, it takes its job with it.
  let job
  for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) process.once(signal, () => (job ? callApi('DELETE', `/api/jobs/${job}`).catch(() => {}) : Promise.resolve()).then(() => process.exit(1)))
  process.exitCode = (await make(folder, mode, { onJob: (name) => (job = name) })) ? 0 : 1
}
