import { describe, expect, it } from 'vitest'
import { failedShown, fileMeta, groupKind, groupTitle, stepFile, stepTitle, thinkingTopic, workSummary, workedFor } from './steps'

describe('stepTitle', () => {
  it("says what pi's tools do, in the present while they run and the past once done", () => {
    expect(stepTitle('read', { path: 'data/sales.csv' }, true)).toBe('Reading sales.csv')
    expect(stepTitle('read', { path: 'data/sales.csv' }, false)).toBe('Read sales.csv')
    expect(stepTitle('write', { path: 'app.py' }, false)).toBe('Wrote app.py')
    expect(stepTitle('edit', { path: 'app.py' }, false)).toBe('Edited app.py')
    expect(stepTitle('bash', { command: 'ls -la\necho done' }, false)).toBe('Ran ls -la')
    expect(stepTitle('grep', { pattern: 'TODO' }, false)).toBe('Searched for TODO')
    expect(stepTitle('ls', {}, false)).toBe('Listed the folder')
  })

  it('falls back to plain words when the input is missing, and to the name for other tools', () => {
    expect(stepTitle('read', undefined, false)).toBe('Read a file')
    expect(stepTitle('bash', { command: '' }, true)).toBe('Running a command')
    expect(stepTitle('google_calendar_insert', { x: 1 }, false)).toBe('Google calendar insert')
    expect(stepTitle('mcp__frames__get_frame', {}, false)).toBe('Frames: Get frame')
  })

  it('cuts a long command to one short line', () => {
    const title = stepTitle('bash', { command: 'x'.repeat(200) }, false)
    expect(title.length).toBeLessThanOrEqual(64)
    expect(title.endsWith('…')).toBe(true)
  })
})

describe('workSummary', () => {
  it('says what a reply did, by the kind of step, in the order pi did them', () => {
    expect(workSummary([undefined])).toBe('Thought')
    expect(workSummary(['bash'])).toBe('Ran a command')
    expect(workSummary([undefined, 'read', 'read', 'bash'])).toBe('Thought, read 2 files and ran a command')
    expect(workSummary(['write', undefined, 'write', 'write'])).toBe('Wrote 3 files and thought')
    expect(workSummary(['grep', 'ls', 'mcp__tapas__notion__search'])).toBe('Looked through files and used a tool')
  })

  it('counts the steps when they are of more than three kinds', () => {
    expect(workSummary([undefined, 'read', 'write', 'bash', 'bash'])).toBe('Worked through 5 steps')
  })
})

describe('stepFile', () => {
  it('is what a write writes, what a read read, and the text an edit puts in', () => {
    expect(stepFile('write', { path: 'src/app.py', content: 'x = 1' }, undefined)).toEqual({ path: 'src/app.py', name: 'app.py', contents: 'x = 1' })
    expect(stepFile('read', { path: 'a.csv' }, 'm,r')).toEqual({ path: 'a.csv', name: 'a.csv', contents: 'm,r' })
    expect(stepFile('edit', { path: 'a.py', oldText: 'a', newText: 'b' }, 'ok')?.contents).toBe('b')
    expect(stepFile('edit', { path: 'a.py', edits: [{ oldText: 'a', newText: 'b' }, { oldText: 'c', newText: 'd' }] }, 'ok')?.contents).toBe('b\n⋯\nd')
  })

  it('is nothing for other steps, or with nothing to show yet', () => {
    expect(stepFile('bash', { command: 'ls' }, 'app.py')).toBeUndefined()
    expect(stepFile('read', { path: 'a.csv' }, undefined)).toBeUndefined()
    expect(stepFile('write', { content: 'x' }, undefined)).toBeUndefined()
  })
})

describe('thinkingTopic', () => {
  it("is the last heading of pi's reasoning, when it has any", () => {
    expect(thinkingTopic('**Reading the file**\n\nLook at columns.\n\n**Picking a chart**\n\nA line chart')).toBe('Picking a chart')
    expect(thinkingTopic('Look at the **columns** first.')).toBeUndefined()
  })
})

describe('groups of steps', () => {
  it("folds pi's file and command steps, and no other", () => {
    expect(groupKind('write')).toBe('write')
    expect(groupKind('bash')).toBe('run')
    expect(groupKind('grep')).toBe('look')
    expect(groupKind('ls')).toBe('look')
    expect(groupKind('mcp__tapas__notion__notion-search')).toBeUndefined()
  })

  it('says how many, in the present while one runs', () => {
    expect(groupTitle('write', 3, false)).toBe('Wrote 3 files')
    expect(groupTitle('write', 3, true)).toBe('Writing 3 files')
    expect(groupTitle('run', 2, false)).toBe('Ran 2 commands')
    expect(groupTitle('look', 4, false)).toBe('Looked through files')
    expect(failedShown(0)).toBeUndefined()
    expect(failedShown(2)).toBe('2 failed')
  })
})

describe('fileMeta', () => {
  it('says the language and how long the file is', () => {
    expect(fileMeta('typescript', 'a\nb\nc\n', true)).toBe('TypeScript · 3 lines')
    expect(fileMeta('python', 'x = 1', true)).toBe('Python · 1 line')
    expect(fileMeta('plain', 'a\nb', true)).toBe('2 lines')
  })

  it('has no line count for an edit, which shows only part of its file', () => {
    expect(fileMeta('python', 'x = 1', false)).toBe('Python')
    expect(fileMeta('plain', 'x', false)).toBe('')
  })
})

describe('workedFor', () => {
  it('says how long pi worked, in minutes and seconds', () => {
    expect(workedFor(85_000)).toBe('Worked for 1m 25s')
    expect(workedFor(8_400)).toBe('Worked for 8s')
    expect(workedFor(120_000)).toBe('Worked for 2m 0s')
    // Never "0s".
    expect(workedFor(200)).toBe('Worked for 1s')
  })
})
