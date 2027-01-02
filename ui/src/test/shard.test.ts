import { expect, it } from 'vitest'
import { planShards } from './shard'

const files = ['a.test.ts', 'b.test.ts', 'c.test.ts', 'd.test.ts', 'e.test.ts']

it('puts every test file in exactly one shard', () => {
  const shards = planShards(files, new Map(), 3)
  expect(shards).toHaveLength(3)
  expect(shards.flat().sort()).toEqual(files)
})

it('balances the shards by the seconds each file took', () => {
  const seconds = new Map([
    ['a.test.ts', 30],
    ['b.test.ts', 15],
    ['c.test.ts', 10],
    ['d.test.ts', 5],
  ])
  // Cut in halves by count, a and b would share a shard of 45 s; by time, a runs alone.
  expect(planShards(files.slice(0, 4), seconds, 2)).toEqual([['a.test.ts'], ['b.test.ts', 'c.test.ts', 'd.test.ts']])
})

it('weighs a file it has no time for as one second, and runs the longest first', () => {
  const seconds = new Map([['e.test.ts', 2.5]])
  expect(planShards(files, seconds, 2)).toEqual([
    ['e.test.ts', 'd.test.ts'],
    ['a.test.ts', 'b.test.ts', 'c.test.ts'],
  ])
})

it('gives every shard the same plan whatever order the files come in', () => {
  const seconds = new Map([['c.test.ts', 4]])
  expect(planShards([...files].reverse(), seconds, 2)).toEqual(planShards(files, seconds, 2))
})
