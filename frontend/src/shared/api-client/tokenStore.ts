// Older builds kept the refresh token in localStorage under this key, where
// any script running on the page could read it. It now lives in an HttpOnly
// cookie set by auth-svc that no JavaScript can touch, so the only thing
// left to do with this key is make sure a token an older build left behind
// doesn't linger.
const LEGACY_REFRESH_TOKEN_STORAGE_KEY = 'neobank.refreshToken'
try {
  localStorage.removeItem(LEGACY_REFRESH_TOKEN_STORAGE_KEY)
} catch {
  // Storage can be unavailable (privacy modes); there is nothing to clean up then.
}

// The access token lives only in memory (a module-level variable) and never
// touches localStorage. It doesn't survive a page reload — the refresh
// cookie is what re-establishes a session after one, via a silent refresh.
let accessToken: string | null = null

export function getAccessToken(): string | null {
  return accessToken
}

export function setAccessToken(token: string | null): void {
  accessToken = token
}

export function clearTokens(): void {
  setAccessToken(null)
}
