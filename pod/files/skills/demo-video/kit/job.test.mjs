import assert from 'node:assert/strict'
import { test } from 'node:test'
import { make } from './job.mjs'

/** The platform's jobs API, whose run ends as outcome after two looks. */
function platform(outcome, over = {}) {
  const calls = []
  let looks = 0
  const api = async (method, path, body) => {
    calls.push([method, path, body])
    const key = `${method} ${path}`
    if (over[key]) return over[key]()
    if (key === 'POST /api/jobs') return '{"name": "video-1"}'
    if (key === 'POST /api/jobs/video-1/run') return '{"id": "7"}'
    if (key === 'GET /api/jobs/video-1') return JSON.stringify({ runs: [{ id: '6', outcome: 'Failed', finishTime: 'x' }, ++looks < 3 ? { id: '7', outcome: 'Running' } : { id: '7', outcome, message: 'Why.', finishTime: 'x' }] })
    if (key.endsWith('/log')) return 'what make.mjs said\n'
    return ''
  }
  const said = []
  return { calls, said, how: { api, say: (s) => said.push(s), wait: async () => {} } }
}
const did = (p) => p.calls.map(([m, path]) => `${m} ${path}`)

test('runs the film as a job, waits for it, says its log and deletes it', async () => {
  const p = platform('Succeeded')
  assert.equal(await make('/home/user/videos/how it works', 'final', p.how), true)
  const body = p.calls[0][2]
  assert.equal(body.template, 'jobs-render')
  assert.deepEqual(body.parameters.map((x) => [x.name, x.default]), [['folder', '/home/user/videos/how it works'], ['mode', 'final']])
  assert.deepEqual(did(p).slice(-3), ['GET /api/jobs/video-1', 'GET /api/jobs/video-1/runs/7/log', 'DELETE /api/jobs/video-1'])
  assert.equal(p.said.at(-1), 'what make.mjs said')
})

test('a run that failed says why, and its job is deleted too', async () => {
  const p = platform('Failed')
  assert.equal(await make('/v', 'draft', p.how), false)
  assert.match(p.said.at(-1), /Failed.*Why/)
  assert.equal(did(p).at(-1), 'DELETE /api/jobs/video-1')
})

test('a job that cannot start is deleted, and the reason comes out', async () => {
  const p = platform('Succeeded', { 'POST /api/jobs/video-1/run': () => Promise.reject(new Error('no room')) })
  await assert.rejects(make('/v', 'draft', p.how), /no room/)
  assert.equal(did(p).at(-1), 'DELETE /api/jobs/video-1')
})

test('a name still taken by the last job gets another', async () => {
  let n = 0
  const p = platform('Succeeded', { 'POST /api/jobs': () => (n++ ? Promise.resolve('{"name": "video-1"}') : Promise.reject(new Error('taken'))) })
  assert.equal(await make('/videos/tour', 'draft', p.how), true)
  assert.equal(p.calls[0][2].displayName, 'Video tour')
  assert.match(p.calls[1][2].displayName, /^Video tour \w+$/)
})
