import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { resolve } from 'path';

// 构建产物直接输出到 FPK 的 app/ui（与入口 config、images 同级）。
export default defineConfig({
  plugins: [react()],
  base: './',
  build: {
    outDir: resolve(__dirname, '../app/ui'),
    emptyOutDir: false, // 保留 fnpack 的 config 与 images/
    chunkSizeWarningLimit: 700,
  },
  server: {
    port: 5175,
    proxy: {
      '/api': { target: 'http://127.0.0.1:8307', changeOrigin: true },
    },
  },
});
