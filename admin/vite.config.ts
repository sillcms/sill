import { tanstackRouter } from '@tanstack/router-plugin/vite';
import react from '@vitejs/plugin-react';
import { defineConfig, loadEnv } from 'vite';

// The admin talks to the Go API on its own origin; in development Vite
// forwards /api there so the session cookie stays same-origin. Media files are
// served by the site front door, not the API listener; the pattern needs a
// path after /media/ so the admin's own /media screen still loads.
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, '.', '');
  return {
    plugins: [tanstackRouter({ target: 'react', autoCodeSplitting: true }), react()],
    server: {
      port: 5173,
      proxy: {
        '/api': env.CMS_API_URL || 'http://localhost:8795',
        '^/media/.+': env.CMS_SITE_URL || 'http://localhost:8080',
      },
    },
  };
});
