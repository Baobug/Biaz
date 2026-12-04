import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'
import {readFileSync} from 'node:fs'

export default defineConfig({
  plugins: [react(), {
    name:'baiz-provider-catalog',
    resolveId(id:string){if(id==='virtual:baiz-provider-presets')return '\0baiz-provider-presets'},
    load(id:string){if(id==='\0baiz-provider-presets')return 'export default '+readFileSync(new URL('../internal/platform/provider-presets.json',import.meta.url),'utf8')},
  }],
  server: { host: '127.0.0.1', port: 39191, strictPort: true, proxy: { '/api': 'http://127.0.0.1:39190', '/healthz': 'http://127.0.0.1:39190' } },
  test: { environment: 'jsdom', setupFiles: './src/test-setup.ts', css: false },
})
