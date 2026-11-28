import { ApiError } from './ApiError'
import * as tokenStore from './tokenStore'
import type { paths } from './schema'

const BASE_URL = '/api'

type AccessTokenResponse = paths['/auth/refresh']['post']['responses']['200']['content']['application/json']

export interface RequestOptions {
  // Set by endpoints that either run before a session exists (register,
  // login, ...) or whose own 401 is a business answer rather than an
  // "access token expired" signal (e.g. /auth/login: wrong password, not a
  // stale token) — those must never trigger the refresh-and-retry flow
  // below.
  skipAuthRetry?: boolean
}

export async function request<T>(
  path: string,
  init: RequestInit = {},
  options: RequestOptions = {},
): Promise<T> {
  const res = await rawFetch(path, init)
  if (res.ok) {
    return parseBody<T>(res)
  }

  // Only a request that was sent with an access token can have failed because
  // that token expired. Without one there is no session to refresh.
  if (res.status === 401 && !options.skipAuthRetry && tokenStore.getAccessToken()) {
    try {
      await refreshAccessToken()
    } catch (err) {
      // An authoritative rejection from the refresh endpoint (invalid,
      // expired, or already-used token; suspended account) means the session
      // is over. A network failure to reach it is handled the same way: this
      // path only runs off a 401 from an authenticated request, so the
      // session is presumed over either way.
      redirectToLogin()
      throw err
    }
    const retryRes = await rawFetch(path, init)
    if (retryRes.ok) {
      return parseBody<T>(retryRes)
    }
    throw await toApiError(retryRes)
  }

  throw await toApiError(res)
}

function rawFetch(path: string, init: RequestInit): Promise<Response> {
  const headers = new Headers(init.headers)
  if (init.body !== undefined) {
    headers.set('Content-Type', 'application/json')
  }
  const accessToken = tokenStore.getAccessToken()
  if (accessToken) {
    headers.set('Authorization', `Bearer ${accessToken}`)
  }
  return fetch(`${BASE_URL}${path}`, { ...init, headers })
}

async function parseBody<T>(res: Response): Promise<T> {
  if (res.status === 204) {
    return undefined as T
  }
  const text = await res.text()
  return (text ? JSON.parse(text) : undefined) as T
}

async function toApiError(res: Response): Promise<ApiError> {
  let body: unknown
  try {
    body = await parseBody(res)
  } catch {
    body = undefined
  }
  const message =
    body && typeof body === 'object' && 'error' in body && typeof (body as { error: unknown }).error === 'string'
      ? (body as { error: string }).error
      : undefined
  return new ApiError(res.status, body, message)
}

// --- single-flight refresh ---
//
// Every request that hits a 401 independently calls getOrStartRefresh().
// The FIRST caller creates refreshPromise and actually performs the
// POST /auth/refresh; every other concurrent caller sees refreshPromise
// already set and awaits that same promise instead of firing its own.
//
// This isn't just an optimization: refresh tokens are single-use/rotating
// (sprint 1). If N requests expiring around the same moment each started
// their own refresh, only the first would succeed — the other N-1 would
// each try to redeem a refresh token some earlier call already consumed,
// get rejected, and wrongly log the user out. Sharing one in-flight
// promise across all of them is what makes that not happen.
let refreshPromise: Promise<string> | null = null

function refreshAccessToken(): Promise<string> {
  if (!refreshPromise) {
    refreshPromise = redeemRefreshCookie()
      .then((res) => {
        tokenStore.setAccessToken(res.access_token)
        return res.access_token
      })
      .catch((err: unknown) => {
        tokenStore.clearTokens()
        throw err
      })
      .finally(() => {
        refreshPromise = null
      })
  }
  return refreshPromise
}

// The refresh token itself never reaches this code: it is an HttpOnly cookie
// the browser attaches to this same-origin request on its own, and the
// rotated replacement comes back the same way.
async function redeemRefreshCookie(): Promise<AccessTokenResponse> {
  const res = await fetch(`${BASE_URL}/auth/refresh`, { method: 'POST', credentials: 'same-origin' })
  if (!res.ok) {
    throw await toApiError(res)
  }
  return parseBody<AccessTokenResponse>(res)
}

// Called once at app startup to silently re-establish a session from the
// refresh cookie — the access token itself is memory-only and never
// survives a reload. Goes through the same single-flight refreshAccessToken
// as the reactive 401 path: React StrictMode double-invokes mount effects
// in dev, which would otherwise fire two concurrent bootstrap calls racing
// to redeem the same single-use refresh token — one would always lose, and
// depending on timing could clear the token the other just set.
//
// JavaScript cannot tell whether the HttpOnly cookie exists, so a visitor
// who never logged in also makes this one request and gets a 401. That is
// the expected answer here, which is why this path never redirects to
// /login: it may be running on /register or /login itself.
export async function bootstrapSession(): Promise<boolean> {
  try {
    await refreshAccessToken()
    return true
  } catch {
    return false
  }
}

function redirectToLogin(): void {
  if (typeof window !== 'undefined') {
    window.location.href = '/login'
  }
}
