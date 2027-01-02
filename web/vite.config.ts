import { defineConfig } from 'vite'
import tailwindcss from '@tailwindcss/vite'
import { readFileSync } from 'node:fs'
import { fileURLToPath, URL } from 'node:url'

export default defineConfig({
  plugins: [
    tailwindcss(),
    {
      // Older pages and external links may still request the original URL.
      name: 'legacy-mark',
      apply: 'build',
      buildStart() {
        this.emitFile({ type: 'asset', fileName: 'mark.svg', source: readFileSync(new URL('./mark.svg', import.meta.url)) })
      },
    },
  ],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
    dedupe: ['react', 'react-dom'],
  },
  build: {
    // The application serves fonts from the same origin under its CSP.
    assetsInlineLimit: file => file.endsWith('.woff2') ? false : undefined,
    license: { fileName: 'licenses.md' },
    rolldownOptions: {
      onwarn(warning, warn) {
        // This is a client-only SPA; dependency RSC markers have no effect here.
        if (warning.code === 'MODULE_LEVEL_DIRECTIVE' && warning.message.includes('use client')) return
        warn(warning)
      },
      output: {
        codeSplitting: {
          // Keep startup dependencies out of the entry so app-only releases reuse their cached files.
          // `$initial` leaves dependencies used only by lazy pages in those pages' chunks.
          groups: [
            { name: 'vendor-react', test: /node_modules[\\/](?:react|react-dom|scheduler)[\\/]/, tags: ['$initial'], priority: 2 },
            { name: 'vendor', test: /node_modules[\\/]/, tags: ['$initial'], priority: 1 },
          ],
        },
      },
    },
  },
  server: {
    host: '127.0.0.1',
    proxy: { '/api': 'http://127.0.0.1:8080' },
  },
})
