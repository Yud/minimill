import { readFileSync } from 'node:fs'
import { homedir } from 'node:os'
import { join } from 'node:path'
import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vitest/config'

// In dev, the page comes from Vite and /api goes to the running daemon,
// with the token from ~/.minimill/daemon.json. The file is read on each
// request: `make dev` restarts the daemon when Go code changes, and each
// start makes a new token. The browser's Origin is Vite's, so it's
// dropped: the daemon refuses commands from other origins.
function daemon(): { url: string; token: string } | undefined {
  try {
    return JSON.parse(readFileSync(join(homedir(), '.minimill', 'daemon.json'), 'utf8'))
  } catch {
    return undefined
  }
}

/** Where the daemon listens unless `minimill start --addr` says otherwise (cmd/minimill/daemon.go). */
const defaultDaemon = 'http://127.0.0.1:7745'

export default defineConfig(({ command }) => {
  const serving = command === 'serve'
  return {
    plugins: [vue()],
    build: { outDir: 'dist', emptyOutDir: true, sourcemap: false },
    server: {
      port: 5173,
      strictPort: true,
      proxy: serving
        ? {
            '/api': {
              target: daemon()?.url ?? defaultDaemon,
              changeOrigin: true,
              configure: (proxy) => {
                proxy.on('proxyReq', (req) => {
                  req.removeHeader('origin')
                  const d = daemon()
                  if (d) req.setHeader('Authorization', `Bearer ${d.token}`)
                })
              },
            },
          }
        : undefined,
    },
    test: { environment: 'jsdom' },
  }
})
