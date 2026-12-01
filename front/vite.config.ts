import { fileURLToPath, URL } from 'node:url';
import react from '@vitejs/plugin-react';
import { defineConfig, loadEnv, type ProxyOptions } from 'vite';

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '');
  const legacyTarget = env.LEGACY_API_TARGET || 'http://127.0.0.1:8091';
  const apiTarget = env.API_TARGET || 'http://127.0.0.1:8091';

  const injectDevToken: NonNullable<ProxyOptions['configure']> = (proxy) => {
    proxy.on('proxyReq', (proxyReq) => {
      if (env.KNOWLEDGE_TEST_TOKEN) {
        proxyReq.setHeader('Authorization', `Bearer ${env.KNOWLEDGE_TEST_TOKEN}`);
      }
    });
  };

  return {
    plugins: [react()],
    resolve: {
      alias: {
        '@': fileURLToPath(new URL('./src', import.meta.url)),
      },
    },
    server: {
      host: '127.0.0.1',
      port: 5173,
      strictPort: true,
      proxy: {
        '/v1': {
          target: legacyTarget,
          configure: injectDevToken,
        },
        '/healthz': {
          target: legacyTarget,
        },
        '/api': {
          target: apiTarget,
        },
      },
    },
    build: {
      sourcemap: true,
      chunkSizeWarningLimit: 900,
    },
  };
});
