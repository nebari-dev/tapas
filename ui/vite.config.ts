import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { loadEnv } from 'vite'
import { defineConfig } from 'vitest/config'
import { BaseSequencer, type TestSpecification } from 'vitest/node'
import { heaviestFirst, planShards } from './src/test/shard'
import { timings } from './src/test/timings'

// CI's shards of about equal time (src/test/shard.ts), by the seconds each
// test file took on CI (src/test/timings.ts, scripts/test/update-ui-timings.sh).
class TimedSequencer extends BaseSequencer {
  // Each file by its path from ui/, as timings.ts names it.
  private byFile(files: TestSpecification[]) {
    const root = this.ctx.config.root.replace(/\/?$/, '/')
    return new Map(files.map((f) => [f.moduleId.startsWith(root) ? f.moduleId.slice(root.length) : f.moduleId, f]))
  }
  async shard(files: TestSpecification[]) {
    const { index, count } = this.ctx.config.shard!
    const byFile = this.byFile(files)
    return planShards([...byFile.keys()], timings, count)[index - 1].map((f) => byFile.get(f)!)
  }
  async sort(files: TestSpecification[]) {
    const byFile = this.byFile(files)
    return heaviestFirst([...byFile.keys()], timings).map((f) => byFile.get(f)!)
  }
}

// The routes the gateway answers. With JAVO_DEV_PROXY set (a gateway URL,
// e.g. http://k3s:30080), `vite` serves the UI with hot reload and sends
// these to the gateway, keeping the browser's Host header so the gateway
// sees its UI host (scripts/dev/remote-up.sh).
const gatewayRoutes = ['/api', '/auth', '/u/', '/branding', '/repos', '/mcp', '/.well-known', '/healthz', '/readyz']

export default defineConfig(({ mode }) => {
  const gateway = loadEnv(mode, '.', 'JAVO_DEV_').JAVO_DEV_PROXY
  const proxy = gateway ? Object.fromEntries(gatewayRoutes.map((r) => [r, { target: gateway, ws: true }])) : undefined
  return {
    plugins: [react(), tailwindcss()],
    // `@/` is src, as shadcn's components import it (tsconfig.json has the same).
    resolve: { alias: { '@': decodeURIComponent(new URL('./src', import.meta.url).pathname) } },
    // The CSP allows images from 'self' only, so assets ship as files, never data: URIs.
    build: { assetsInlineLimit: 0 },
    // KindLogo.test.tsx reads the kind enum from the Go model, and
    // ConnectorLogo.test.tsx the connector catalogue the gateway ships.
    server: { fs: { allow: ['.', '../internal/model', '../internal/connectors/catalog'] }, proxy },
    test: {
      environment: 'jsdom',
      setupFiles: ['./src/test/setup.ts'],
      // Off, except the sheets in src/styles, which theme.test.ts and tailwind.test.ts read (?raw).
      css: { include: [/src\/styles\/[^/]+\.css/] },
      sequence: { sequencer: TimedSequencer },
    },
  }
})
