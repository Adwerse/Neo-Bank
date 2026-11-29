import { defineConfig, loadEnv } from 'vite'
import type { Plugin } from 'vite'
import react from '@vitejs/plugin-react'

// contentSecurityPolicy adds a CSP <meta> to the production build only.
//
// The policy is defense in depth against XSS: even if markup or script got
// injected, the browser would refuse to run script from anywhere but this
// origin and Stripe, and refuse to send data anywhere but this origin,
// Stripe, and the avatar store. It is build-only because the dev server
// injects an inline React Refresh preamble that `script-src 'self'` would
// block, breaking hot reload.
//
// Stripe origins follow Stripe's published list for Stripe.js and the
// Payment Element (docs.stripe.com/security/guide): js.stripe.com and its
// subdomains for script and frames, hooks.stripe.com for 3D Secure
// redirects, api.stripe.com for API calls, and link.com for Link, which
// the Payment Element can show. avatarOrigin is MinIO: avatars are uploaded
// to it with XHR through presigned POSTs and displayed from presigned GETs.
//
// 'self' in connect-src also covers the same-origin WebSocket (/ws).
// style-src keeps 'unsafe-inline' because React and recharts set style
// attributes; scripts get no such allowance.
function contentSecurityPolicy(avatarOrigin: string): Plugin {
  const policy = [
    "default-src 'self'",
    "script-src 'self' https://js.stripe.com https://*.js.stripe.com",
    'frame-src https://js.stripe.com https://*.js.stripe.com https://hooks.stripe.com https://link.com https://*.link.com',
    `connect-src 'self' https://api.stripe.com https://link.com https://*.link.com ${avatarOrigin}`,
    `img-src 'self' data: blob: https://*.link.com ${avatarOrigin}`,
    "style-src 'self' 'unsafe-inline'",
    "font-src 'self' data:",
    "object-src 'none'",
    "base-uri 'self'",
    "form-action 'self'",
  ].join('; ')

  return {
    name: 'neobank-content-security-policy',
    apply: 'build',
    transformIndexHtml() {
      return [
        {
          tag: 'meta',
          attrs: { 'http-equiv': 'Content-Security-Policy', content: policy },
          injectTo: 'head-prepend',
        },
      ]
    },
  }
}

// https://vite.dev/config/
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), 'VITE_')
  // Origin only: a path or trailing slash in the variable must not end up
  // in the policy.
  const avatarOrigin = new URL(env.VITE_AVATAR_ORIGIN || 'http://localhost:9000').origin

  return {
    plugins: [react(), contentSecurityPolicy(avatarOrigin)],
    server: {
      proxy: {
        // The Gateway (services/gateway) exposes routes directly under
        // /auth/*, /accounts/*, etc — it has no "/api" prefix of its own (see
        // gateway/proxy.go). The frontend calls everything under "/api/*" so
        // the browser only ever sees one origin (this dev server); the rewrite
        // strips "/api" before forwarding to the Gateway. This removes the
        // CORS problem entirely in dev — production needs a different answer
        // (Gateway serving the built static files, or CORS headers), see the
        // root README.
        '/api': {
          target: 'http://localhost:8080',
          changeOrigin: true,
          rewrite: (path) => path.replace(/^\/api/, ''),
        },
        // gateway/ws.go serves GET /ws with no "/api" prefix of its own —
        // proxied as-is (no rewrite) so the frontend can dial it same-origin
        // via shared/ws-client/wsUrl.ts, same reasoning as /api above.
        '/ws': {
          target: 'ws://localhost:8080',
          ws: true,
        },
      },
    },
  }
})
