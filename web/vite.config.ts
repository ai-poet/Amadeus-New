import path from 'node:path';
import { defineConfig, loadEnv } from 'vite';
import vue from '@vitejs/plugin-vue';

export default defineConfig((env) => {
  const viteEnv = loadEnv(env.mode, process.cwd(), '');
  const devProxyTarget = viteEnv.VITE_DEV_PROXY_TARGET || 'http://127.0.0.1:39200';
  const devWsTarget = devProxyTarget.replace(/^http/i, 'ws');

  return {
    resolve: {
      alias: {
        '@': path.resolve(process.cwd(), 'src'),
      },
    },
    css: {
      postcss: {
        plugins: [],
      },
    },
    plugins: [vue()],
    server: {
      host: '127.0.0.1',
      port: 5173,
      proxy: {
        '/xiaozhi/v1': {
          target: devWsTarget,
          ws: true,
          changeOrigin: true,
        },
        '/xiaozhi': {
          target: devProxyTarget,
          changeOrigin: true,
        },
        '/api/system': {
          target: devProxyTarget,
          changeOrigin: true,
        },
      },
    },
    build: {
      outDir: 'dist',
      emptyOutDir: true,
      minify: 'terser',
      terserOptions: {
        compress: {
          drop_console: true,
          drop_debugger: true,
        },
      },
      reportCompressedSize: false,
      sourcemap: false,
    },
  };
});
