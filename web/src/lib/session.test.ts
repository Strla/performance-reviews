import { QueryClient } from '@tanstack/react-query'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { meQueryKey, meQueryOptions, refreshSession, watchSession } from './session'

const person = (id: string) => ({
  id,
  name: 'Ana Kovač',
  email: 'ana@example.com',
  role: 'admin',
  organizationName: 'Example',
})
const ana = person('0193b0c4-8a9e-7c3e-9a51-6f2d1c0b9e11')
const bo = person('0193b0c4-8a9e-7c3e-9a51-6f2d1c0b9e12')

// Answers GET /api/me with whoever `server.me` is.
function serve(server: { me: unknown }) {
  vi.stubGlobal(
    'fetch',
    vi.fn<typeof fetch>(async () =>
      server.me
        ? Response.json(server.me)
        : new Response(JSON.stringify({ type: 'about:blank', title: 'Unauthorized', status: 401 }), {
            status: 401,
            headers: { 'Content-Type': 'application/problem+json' },
          }),
    ),
  )
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('refreshSession', () => {
  it("forgets the previous person's data and asks who is signed in now", async () => {
    const server = { me: ana }
    serve(server)
    const queryClient = new QueryClient()
    queryClient.setQueryData(['/api/goals'], ['a goal of the previous person'])
    queryClient.setQueryData(meQueryKey, bo)

    expect(await refreshSession(queryClient)).toEqual(ana)
    expect(queryClient.getQueryData(['/api/goals'])).toBeUndefined()
  })
})

describe('watchSession', () => {
  async function setUp() {
    const server: { me: unknown } = { me: ana }
    serve(server)
    const queryClient = new QueryClient()
    const onChange = vi.fn<() => void>()
    watchSession(queryClient, onChange)
    await queryClient.query(meQueryOptions)
    const refetch = () => queryClient.refetchQueries({ queryKey: meQueryKey })
    return { server, queryClient, onChange, refetch }
  }

  it('reports a session that ended', async () => {
    const { server, onChange, refetch } = await setUp()
    server.me = null
    await refetch()
    expect(onChange).toHaveBeenCalledTimes(1)
  })

  it('reports another person signed in', async () => {
    const { server, onChange, refetch } = await setUp()
    server.me = bo
    await refetch()
    expect(onChange).toHaveBeenCalledTimes(1)
  })

  it('stays quiet while the same person stays signed in, and when someone signs in', async () => {
    const { server, queryClient, onChange, refetch } = await setUp()
    await refetch()

    queryClient.setQueryData(meQueryKey, null)
    server.me = bo
    await refetch()

    expect(onChange).not.toHaveBeenCalled()
  })

  it("stays quiet about the app's own changes, such as signing out", async () => {
    const { queryClient, onChange } = await setUp()
    queryClient.setQueryData(meQueryKey, null)
    expect(onChange).not.toHaveBeenCalled()
  })
})
