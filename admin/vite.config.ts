import { tanstackRouter } from '@tanstack/router-plugin/vite';
import react from '@vitejs/plugin-react';
import { defineConfig, loadEnv } from 'vite';

// The admin talks to the Go API on its own origin; in development Vite
// forwards /api there so the session cookie stays same-origin, and /media so
// library thumbnails load.
export default defineConfig(({ mode }) => {
  const target = loadEnv(mode, '.', '').CMS_API_URL || 'http://localhost:8795';
  return {
    plugins: [tanstackRouter({ target: 'react', autoCodeSplitting: true }), react()],
    server: {
      port: 5173,
      proxy: { '/api': target, '/media': target },
    },
  };
});
