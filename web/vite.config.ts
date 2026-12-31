import path from 'path'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: 'http://localhost:8080',
        changeOrigin: true,
        ws: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
    rollupOptions: {
      output: {
        // Keep shared vendors & icons in cohesive cached chunks so lazy routes
        // never trigger dozens of 0.3 KB HTTP icon requests on navigation.
        manualChunks(rawId) {
          const id = rawId.replace(/\\/g, '/')
          if (!id.includes('/node_modules/')) return undefined
          if (
            id.includes('/node_modules/react/') ||
            id.includes('/node_modules/react-dom/') ||
            id.includes('/node_modules/react-router') ||
            id.includes('/node_modules/scheduler/')
          ) {
            return 'vendor-react'
          }
          if (id.includes('/node_modules/lucide-react/')) {
            return 'vendor-icons'
          }
          if (
            id.includes('/node_modules/@radix-ui/') ||
            id.includes('/node_modules/cmdk/') ||
            id.includes('/node_modules/sonner/') ||
            id.includes('/node_modules/class-variance-authority/') ||
            id.includes('/node_modules/clsx/') ||
            id.includes('/node_modules/tailwind-merge/')
          ) {
            return 'vendor-ui'
          }
          if (id.includes('/node_modules/@xterm/')) {
            return 'vendor-terminal'
          }
          if (
            id.includes('/node_modules/recharts/') ||
            id.includes('/node_modules/d3-') ||
            id.includes('/node_modules/victory-vendor/') ||
            id.includes('/node_modules/lodash') ||
            id.includes('/node_modules/decimal.js-light/') ||
            id.includes('/node_modules/eventemitter3/')
          ) {
            return 'vendor-charts'
          }
          if (
            id.includes('/node_modules/react-markdown/') ||
            id.includes('/node_modules/remark-') ||
            id.includes('/node_modules/rehype-') ||
            id.includes('/node_modules/mdast-') ||
            id.includes('/node_modules/micromark') ||
            id.includes('/node_modules/unist-') ||
            id.includes('/node_modules/hast-') ||
            id.includes('/node_modules/vfile') ||
            id.includes('/node_modules/property-information/') ||
            id.includes('/node_modules/space-separated-tokens/') ||
            id.includes('/node_modules/comma-separated-tokens/')
          ) {
            return 'vendor-markdown'
          }
          return undefined
        },
      },
    },
  },
})
