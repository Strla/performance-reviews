import { vi } from 'vitest'
import type {
  AuditEventOutput,
  MeOutput,
  PasskeyOutput,
  PeopleImportPreviewOutput,
  PeopleImportResultOutput,
  PersonChange,
  PersonOutput,
  StatusOutput,
} from '@/api/gen/model'

export const ana: MeOutput = {
  id: '0193b0c4-8a9e-7c3e-9a51-6f2d1c0b9e11',
  name: 'Ana Kovač',
  email: 'ana@example.com',
  role: 'admin',
  organizationName: 'Example',
}

export function problem(status: number, title: string, code?: string) {
  return new Response(JSON.stringify({ type: 'about:blank', title, status, ...(code && { code }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })
}

const base64url = (bytes: Uint8Array) => btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
const randomId = (length: number) => base64url(crypto.getRandomValues(new Uint8Array(length)))

// A passkey the fake server knows: what the list shows, and the credential ID it was registered with.
export type FakePasskey = PasskeyOutput & { credentialId: string }

// A stand-in for the server's auth and passkey endpoints, installed as `fetch`. Its state is what the server
// would remember: who the session cookie belongs to, which link tokens still work, and Ana's passkeys. It
// checks no WebAuthn signature: the browser's virtual authenticator answers the options it sends.
export function fakeApi() {
  const state = {
    me: null as MeOutput | null,
    signOutFails: false,
    meFails: false,
    signInTokens: new Set<string>(),
    setupTokens: new Set<string>(),
    passkeys: [] as FakePasskey[],
    passkeySignInBusy: false,
    otherSessions: 0,
    // Email codes: whether the server sends them, the code it sent last, and how it answers.
    emailCodes: false,
    sentCode: null as string | null,
    codeRequestsRefused: false,
    codeGone: false,
    codeTriesLocked: false,
    // Single sign-on: the provider's name when the server is set up with one, and how a start is answered.
    singleSignOn: null as string | null,
    singleSignOnStart: 'ok' as 'ok' | 'unavailable' | 'tooMany',
    // Whether the session is too old to change passkeys, so the server asks the person to sign in again.
    staleSession: false,
    // The organization's people and departments. Ana, the signed-in admin, should be among the people when a test
    // shows them; peopleWith() adds her.
    people: [] as PersonOutput[],
    departments: [] as { id: string; name: string }[],
    // What the import endpoints answer, in turn: previews, and for importing, a result or 'plan-changed'.
    importPreviews: [] as PeopleImportPreviewOutput[],
    importAnswers: [] as (PeopleImportResultOutput | 'plan-changed')[],
    // The audit log, newest first, served in pages of auditPageSize as the server does; and the status page's answer.
    auditEvents: [] as AuditEventOutput[],
    auditPageSize: 50,
    status: healthyStatus() as StatusOutput,
    userHandle: randomId(32),
    requests: [] as { method: string; path: string; body: unknown }[],
  }

  const passkey = (passkey: FakePasskey): PasskeyOutput => {
    const { credentialId: _, ...shown } = passkey
    return shown
  }

  // The people and departments endpoints, with the server's rules: admins change things, members see the active
  // people, and refused changes answer with the server's problem codes. Undefined for any other path.
  const peopleRoutes = (method: string, path: string, body: unknown): Response | undefined => {
    if (!path.startsWith('/api/people') && !path.startsWith('/api/departments')) return undefined
    const me = state.me
    if (!me) return problem(401, 'Unauthorized')
    const admin = me.role === 'admin'
    const find = (id: string) => state.people.find((person) => person.id === id)
    const below = (id: string): Set<string> => {
      const found = new Set<string>()
      for (const report of state.people.filter(({ managerId }) => managerId === id)) {
        found.add(report.id)
        for (const further of below(report.id)) found.add(further)
      }
      return found
    }
    const emailTaken = (email: string, except?: string) =>
      state.people.some((person) => person.id !== except && person.email.toLowerCase() === email.toLowerCase())
    const activeAdmins = () => state.people.filter(({ role, status }) => role === 'admin' && status === 'active')

    if (method === 'GET' && path === '/api/people') {
      return Response.json(admin ? state.people : state.people.filter(({ status }) => status === 'active'))
    }
    if (method === 'GET' && path === '/api/departments') {
      return Response.json(
        state.departments.map((department) => ({
          ...department,
          peopleCount: state.people.filter(({ departmentId, status }) => departmentId === department.id && status === 'active').length,
        })),
      )
    }
    if (!admin && method !== 'GET') return problem(403, 'Forbidden')

    if (method === 'POST' && path === '/api/people/import/preview') {
      const preview = state.importPreviews.shift()
      return preview ? Response.json(preview) : problem(500, 'Internal Server Error')
    }
    if (method === 'POST' && path === '/api/people/import') {
      const answer = state.importAnswers.shift()
      if (answer === 'plan-changed') return problem(409, 'Conflict', 'plan-changed')
      return answer ? Response.json(answer) : problem(500, 'Internal Server Error')
    }

    if (method === 'POST' && path === '/api/people') {
      const change = body as PersonChange
      if (emailTaken(change.email)) return problem(409, 'Conflict', 'email-taken')
      const added: PersonOutput = { id: crypto.randomUUID(), status: 'active', ...change }
      state.people.push(added)
      return Response.json(added, { status: 201 })
    }

    const personMatch = /^\/api\/people\/([0-9a-f-]{36})(\/deactivate|\/reactivate)?$/.exec(path)
    if (personMatch) {
      const [, id = '', action] = personMatch
      const person = find(id)
      if (!person || (!admin && person.status !== 'active')) return problem(404, 'Not Found')
      if (method === 'GET' && !action) return Response.json(person)
      if (method === 'PUT' && !action) {
        const change = body as PersonChange
        if (emailTaken(change.email, id)) return problem(409, 'Conflict', 'email-taken')
        if (change.managerId && (change.managerId === id || below(id).has(change.managerId))) return problem(409, 'Conflict', 'manager-cycle')
        if (person.role === 'admin' && change.role !== 'admin' && activeAdmins().length === 1) return problem(409, 'Conflict', 'last-admin')
        const { title: _t, departmentId: _d, managerId: _m, ...kept } = person
        const updated: PersonOutput = { ...kept, ...change }
        state.people[state.people.indexOf(person)] = updated
        return Response.json(updated)
      }
      if (method === 'POST' && action === '/deactivate') {
        if (id === me.id) return problem(409, 'Conflict', 'own-account')
        if (person.status !== 'active') return problem(409, 'Conflict', 'status-unchanged')
        const successor = (body as { reportsMoveTo?: string } | undefined)?.reportsMoveTo ?? person.managerId
        for (const report of state.people) {
          if (report.id === successor && report.managerId === id) report.managerId = person.managerId
        }
        for (const report of state.people) {
          if (report.managerId === id && report.status === 'active') report.managerId = successor
          if (report.managerId === undefined) delete report.managerId
        }
        Object.assign(person, { status: 'deactivated', role: 'member', deactivatedAt: new Date().toISOString() })
        return Response.json(person)
      }
      if (method === 'POST' && action === '/reactivate') {
        if (person.status === 'active') return problem(409, 'Conflict', 'status-unchanged')
        person.status = 'active'
        delete person.deactivatedAt
        return Response.json(person)
      }
    }

    if (method === 'POST' && path === '/api/departments') {
      const { name } = body as { name: string }
      if (state.departments.some((department) => department.name.toLowerCase() === name.toLowerCase())) return problem(409, 'Conflict', 'department-taken')
      const added = { id: crypto.randomUUID(), name }
      state.departments.push(added)
      return Response.json({ ...added, peopleCount: 0 }, { status: 201 })
    }
    const departmentId = /^\/api\/departments\/([0-9a-f-]{36})$/.exec(path)?.[1]
    const department = state.departments.find(({ id }) => id === departmentId)
    if (department && method === 'PUT') {
      department.name = (body as { name: string }).name
      return Response.json({ ...department, peopleCount: state.people.filter((person) => person.departmentId === department.id).length })
    }
    if (department && method === 'DELETE') {
      state.departments = state.departments.filter(({ id }) => id !== department.id)
      for (const person of state.people) if (person.departmentId === department.id) delete person.departmentId
      return new Response(null, { status: 204 })
    }
    return problem(404, 'Not Found')
  }

  // The audit log and status endpoints, for admins only. Undefined for any other path.
  const adminRoutes = (method: string, path: string): Response | undefined => {
    const url = new URL(path, location.origin)
    if (method !== 'GET' || (url.pathname !== '/api/audit-events' && url.pathname !== '/api/admin/status')) return undefined
    if (!state.me) return problem(401, 'Unauthorized')
    if (state.me.role !== 'admin') return problem(403, 'Forbidden')
    if (url.pathname === '/api/admin/status') return Response.json(state.status)

    const action = url.searchParams.get('action')
    const person = url.searchParams.get('person')
    const before = url.searchParams.get('before')
    const matching = state.auditEvents.filter(
      (event) => (!action || event.action === action) && (!person || event.actorId === person || (event.subjectType === 'person' && event.subjectId === person)),
    )
    const start = before ? matching.findIndex(({ id }) => id === before) + 1 : 0
    const events = matching.slice(start, start + state.auditPageSize)
    const next = start + state.auditPageSize < matching.length ? events.at(-1)?.id : undefined
    return Response.json({ events, ...(next && { next }) })
  }

  const fetch = vi.fn<typeof globalThis.fetch>(async (input, init) => {
    const method = init?.method ?? 'GET'
    const path = String(input)
    const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined
    state.requests.push({ method, path, body })

    const people = peopleRoutes(method, path, body)
    if (people) return people

    const admin = adminRoutes(method, path)
    if (admin) return admin

    const passkeyId = /^\/api\/me\/passkeys\/([0-9a-f-]{36})$/.exec(path)?.[1]
    if (passkeyId) {
      if (!state.me) return problem(401, 'Unauthorized')
      const found = state.passkeys.find(({ id }) => id === passkeyId)
      if (!found) return problem(404, 'Not Found')
      if (method === 'DELETE' && state.staleSession) return problem(403, 'Forbidden', 'sign-in-again')
      if (method === 'PATCH') {
        found.name = (body as { name: string }).name.trim()
        return Response.json(passkey(found))
      }
      if (method === 'DELETE') {
        state.passkeys = state.passkeys.filter(({ id }) => id !== passkeyId)
        return new Response(null, { status: 204 })
      }
    }

    switch (`${method} ${path}`) {
      case 'GET /api/auth/methods':
        return Response.json({
          emailCode: state.emailCodes,
          ...(state.singleSignOn && { singleSignOn: { name: state.singleSignOn } }),
        })
      case 'POST /api/auth/oidc/start':
        if (!state.singleSignOn || state.singleSignOnStart === 'unavailable') return problem(503, 'Service Unavailable')
        if (state.singleSignOnStart === 'tooMany') return problem(429, 'Too Many Requests')
        return Response.json({ url: 'https://sso.example.com/auth?state=fake' })
      case 'POST /api/auth/email-code': {
        if (!state.emailCodes) return problem(503, 'Service Unavailable')
        if (state.codeRequestsRefused) return problem(429, 'Too Many Requests')
        // The server answers the same for any address; only Ana's gets a code.
        if ((body as { email: string }).email.toLowerCase() === ana.email) state.sentCode = '482913'
        return new Response(null, { status: 202 })
      }
      case 'POST /api/auth/email-code/sign-in': {
        if (!state.emailCodes) return problem(503, 'Service Unavailable')
        if (state.codeTriesLocked) return problem(429, 'Too Many Requests')
        if (state.codeGone || !state.sentCode) return problem(410, 'Gone')
        if ((body as { code: string }).code !== state.sentCode) return problem(403, 'Forbidden')
        state.sentCode = null
        state.me = ana
        return new Response(null, { status: 204 })
      }
      case 'POST /api/auth/passkey/options':
        if (state.passkeySignInBusy) return problem(503, 'Service Unavailable')
        return Response.json({ publicKey: { challenge: randomId(32), rpId: location.hostname, userVerification: 'required', timeout: 60_000 } })
      case 'POST /api/auth/passkey': {
        const { id } = body as { id: string }
        if (!state.passkeys.some(({ credentialId }) => credentialId === id)) return problem(403, 'Forbidden')
        state.me = ana
        return new Response(null, { status: 204 })
      }
      case 'DELETE /api/me/other-sessions': {
        if (!state.me) return problem(401, 'Unauthorized')
        const ended = state.otherSessions
        state.otherSessions = 0
        return Response.json({ ended })
      }
      case 'GET /api/me/passkeys':
        if (!state.me) return problem(401, 'Unauthorized')
        return Response.json(state.passkeys.map(passkey))
      case 'POST /api/me/passkeys/options':
        if (!state.me) return problem(401, 'Unauthorized')
        if (state.staleSession) return problem(403, 'Forbidden', 'sign-in-again')
        if (state.passkeys.length >= 20) return problem(409, 'Conflict')
        return Response.json({ publicKey: registrationOptions(state.me, state.userHandle, state.passkeys) })
      case 'POST /api/me/passkeys': {
        if (!state.me) return problem(401, 'Unauthorized')
        const { name, credential } = body as { name?: string; credential: { id: string } }
        if (state.passkeys.some(({ credentialId }) => credentialId === credential.id)) return problem(409, 'Conflict')
        const added: FakePasskey = {
          id: crypto.randomUUID(),
          name: name ?? 'Passkey',
          synced: false,
          createdAt: new Date().toISOString(),
          credentialId: credential.id,
        }
        state.passkeys.push(added)
        return Response.json(passkey(added), { status: 201 })
      }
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

// The options the server sends to create a passkey, as WebAuthn Level 3's JSON.
export function registrationOptions(me: MeOutput, userHandle: string, existing: FakePasskey[]): PublicKeyCredentialCreationOptionsJSON {
  return {
    challenge: randomId(32),
    rp: { id: location.hostname, name: 'Performance Reviews' },
    user: { id: userHandle, name: me.email, displayName: me.name },
    pubKeyCredParams: [
      { type: 'public-key', alg: -7 },
      { type: 'public-key', alg: -257 },
    ],
    authenticatorSelection: { residentKey: 'required', userVerification: 'required' },
    excludeCredentials: existing.map(({ credentialId }) => ({ type: 'public-key', id: credentialId })),
    attestation: 'none',
    timeout: 60_000,
  }
}

// Ana as a person in the organization, the signed-in admin of most tests.
export const anaPerson: PersonOutput = { id: ana.id, name: ana.name, email: ana.email, role: 'admin', status: 'active' }

// A person for a test's organization, with a fresh ID.
export function personNamed(name: string, extra: Partial<PersonOutput> = {}): PersonOutput {
  const email = `${name.split(' ')[0]!.toLowerCase()}@example.com`
  return { id: crypto.randomUUID(), name, email, role: 'member', status: 'active', ...extra }
}

// What the status page shows for a server where everything works.
export function healthyStatus(): StatusOutput {
  return {
    version: 'v0.1.0',
    startedAt: '2026-12-02T08:00:00Z',
    database: { serverVersion: '19.1', schemaVersion: 14, expectedSchemaVersion: 14 },
    email: { configured: true, host: 'smtp.example.com', port: 587, from: 'reviews@example.com' },
    singleSignOn: { configured: false },
    jobs: { available: 0, running: 0, retryable: 0, scheduled: 1, discarded: 0, recentFailures: [] },
    people: { active: 12, deactivated: 1, admins: 2 },
    auditRetentionDays: 365,
  }
}

// An audit event, newest-first lists are made of these; at counts down from a fixed time so order is stable.
export function auditEvent(index: number, extra: Partial<AuditEventOutput> = {}): AuditEventOutput {
  return {
    id: crypto.randomUUID(),
    at: new Date(Date.UTC(2026, 11, 2, 9, 0) - index * 60_000).toISOString(),
    actorType: 'person',
    actorId: ana.id,
    actorName: ana.name,
    action: 'person.created',
    subjectType: 'person',
    details: {},
    ...extra,
  }
}
