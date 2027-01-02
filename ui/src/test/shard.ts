// How CI cuts the UI tests into shards of about equal time (vite.config.ts's
// sequencer, `vitest run --shard=<i>/<n>`): each test file goes to exactly
// one shard, whole, weighed by the seconds it took on CI (timings.ts; a file
// not listed weighs 1 s). The heaviest file goes first, each to the shard
// with the least time so far, and each shard runs its heaviest files first.
// Vitest's own cut is by count, so one shard could get the slowest files.

/** The weight of a file and the order the files run in: heaviest first, then by path. */
export function heaviestFirst(files: readonly string[], seconds: ReadonlyMap<string, number>): string[] {
  const weight = (f: string) => seconds.get(f) ?? 1
  return [...files].sort((a, b) => weight(b) - weight(a) || (a < b ? -1 : a > b ? 1 : 0))
}

/** count shards of files, each in the order it runs. */
export function planShards(files: readonly string[], seconds: ReadonlyMap<string, number>, count: number): string[][] {
  const shards: string[][] = Array.from({ length: count }, () => [])
  const load = new Array<number>(count).fill(0)
  for (const f of heaviestFirst(files, seconds)) {
    let best = 0
    for (let s = 1; s < count; s++) if (load[s] < load[best]) best = s
    shards[best].push(f)
    load[best] += seconds.get(f) ?? 1
  }
  return shards
}
