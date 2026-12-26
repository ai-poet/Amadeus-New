import path from 'node:path';
import { defineConfig } from 'vitest/config';

/**
 * Pure-logic unit tests for the sanitized Amadeus WebView frontend.
 */
export default defineConfig({
  resolve: {
    alias: { '@': path.resolve(process.cwd(), 'src') },
  },
  css: {
    postcss: {
      plugins: [],
    },
  },
  test: {
    environment: 'node',
    include: ['src/app/**/*.spec.ts'],
  },
});
