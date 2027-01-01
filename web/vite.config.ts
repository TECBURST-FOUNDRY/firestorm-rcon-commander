// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'
import { fileURLToPath, URL } from 'node:url'

export default defineConfig({
  plugins: [vue(), tailwindcss()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: {
    port: 5173,
    proxy: { '/api': { target: 'http://127.0.0.1:8790', changeOrigin: false } },
  },
  // flags stay files (cached, not in the JS bundle); everything else keeps Vite's 4 kB default
  build: {
    outDir: 'dist',
    emptyOutDir: false,
    chunkSizeWarningLimit: 600,
    assetsInlineLimit: (file, content) =>
      file.includes('flag-icons') ? false : content.length <= 4096 ? undefined : false,
  },
  test: { environment: 'node', include: ['src/**/*.test.ts'] },
})
