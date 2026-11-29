import { describe, expect, it, vi } from 'vitest'
import { createQueryClient } from './query-client'

const failure = (status?: number) => Object.assign(new Error('request failed'), { status })
const networkFailure = () => new TypeError('Failed to fetch')

describe('createQueryClient', () => {
  it('reports a 401 from a query or a mutation, and no other failure', async () => {
    const onUnauthorized = vi.fn<() => void>()
    const queryClient = createQueryClient(onUnauthorized)

    const fail = (status?: number) => async () => {
      throw failure(status)
    }

    await expect(queryClient.query({ queryKey: ['a'], queryFn: fail(401), retry: false })).rejects.toThrow('request failed')
    expect(onUnauthorized).toHaveBeenCalledTimes(1)

    await expect(queryClient.getMutationCache().build(queryClient, { mutationFn: fail(401) }).execute(undefined)).rejects.toThrow('request failed')
    expect(onUnauthorized).toHaveBeenCalledTimes(2)

    await expect(queryClient.query({ queryKey: ['b'], queryFn: fail(403), retry: false })).rejects.toThrow('request failed')
    await expect(queryClient.query({ queryKey: ['c'], queryFn: fail(500), retry: false })).rejects.toThrow('request failed')
    expect(onUnauthorized).toHaveBeenCalledTimes(2)
  })

  it.each([
    { name: 'a network failure', error: networkFailure(), retries: true },
    { name: 'a 500', error: failure(500), retries: true },
    { name: 'a 503', error: failure(503), retries: true },
    { name: 'a 400', error: failure(400), retries: false },
    { name: 'a 401', error: failure(401), retries: false },
    { name: 'a 404', error: failure(404), retries: false },
    { name: 'an unreadable answer', error: new SyntaxError('Unexpected token <'), retries: false },
  ])('retries $name: $retries', ({ error, retries }) => {
    const retry = createQueryClient(() => {}).getDefaultOptions().queries?.retry
    if (typeof retry !== 'function') {
      throw new Error('retry is not a function')
    }

    expect(retry(0, error)).toBe(retries)
    expect(retry(1, error)).toBe(retries)
    expect(retry(2, error)).toBe(false)
  })
})
