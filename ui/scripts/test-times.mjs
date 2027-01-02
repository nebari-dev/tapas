// Prints "<file> <seconds>" for each test file in a vitest JSON report
// (vitest run --reporter=json --outputFile.json=<report>), the lines of
// src/test/timings.txt. A file weighs its tests' time plus 0.3 s for the
// environment and imports vitest sets up for each file.
//
// Usage: node scripts/test-times.mjs <report.json>
import { readFileSync } from 'node:fs'
import { relative } from 'node:path'

const report = JSON.parse(readFileSync(process.argv[2], 'utf8'))
const root = new URL('..', import.meta.url).pathname
for (const r of report.testResults) {
  console.log(`${relative(root, r.name)} ${((r.endTime - r.startTime) / 1000 + 0.3).toFixed(2)}`)
}
