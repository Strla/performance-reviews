import { vi } from 'vitest'
import type { MeOutput } from '@/api/gen/model'

export const ana: MeOutput = {
  id: '0193b0c4-8a9e-7c3e-9a51-6f2d1c0b9e11',
  name: 'Ana Kovač',
  email: 'ana@example.com',
  role: 'admin',
  organizationName: 'Example',
}

function problem(status: number, title: string) {
  return new Response(JSON.stringify({ type: 'about:blank', title, status }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })
}

// A stand-in for the server's auth endpoints, installed as `fetch`. Its state is what the server would
// remember: who the session cookie belongs to and which link tokens still work.
export function fakeApi() {
  const state = {
    me: null as MeOutput | null,
    signOutFails: false,
    meFails: false,
    signInTokens: new Set<string>(),
    setupTokens: new Set<string>(),
    requests: [] as { method: string; path: string; body: unknown }[],
  }

  const fetch = vi.fn<typeof globalThis.fetch>(async (input, init) => {
    const method = init?.method ?? 'GET'
    const path = String(input)
    const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined
    state.requests.push({ method, path, body })

    switch (`${method} ${path}`) {
      case 'GET /api/me':
        if (state.meFails) return problem(500, 'Internal Server Error')
        return state.me ? Response.json(state.me) : problem(401, 'Unauthorized')
      case 'POST /api/auth/link': {
        const { token } = body as { token: string }
        if (!state.signInTokens.delete(token)) return problem(403, 'Forbidden')
        state.me = ana
        return new Response(null, { status: 204 })
      }
      case 'POST /api/auth/setup': {
        const { token, organizationName, name, email } = body as Record<string, string>
        if (!state.setupTokens.delete(token)) return problem(403, 'Forbidden')
        state.me = { ...ana, organizationName, name, email }
        return new Response(null, { status: 204 })
      }
      case 'POST /api/auth/sign-out':
        if (state.signOutFails) return problem(500, 'Internal Server Error')
        state.me = null
        return new Response(null, { status: 204 })
      default:
        return problem(404, 'Not Found')
    }
  })

  vi.stubGlobal('fetch', fetch)

  const requestsTo = (method: string, path: string) =>
    state.requests.filter((request) => request.method === method && request.path === path)

  return { state, requestsTo }
}
