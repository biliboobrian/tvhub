import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// In dev (`npm run dev`) the API and the streams are served by the Go
// backend, expected on port 8080.
const backend = 'http://localhost:8080'

export default defineConfig({
  plugins: [vue()],
  build: { chunkSizeWarningLimit: 1000 },
  server: {
    proxy: {
      '/api': backend,
      '/stream': backend,
      '/playlist.m3u': backend,
    },
  },
})
