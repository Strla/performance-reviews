import { describe, expect, it, vi } from 'vitest'
import { createQueryClient } from './query-client'

const failure = (status?: number) => Object.assign(new Error('request failed'), { status })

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
    { status: undefined, retries: true },
    { status: 500, retries: true },
    { status: 503, retries: true },
    { status: 400, retries: false },
    { status: 401, retries: false },
    { status: 404, retries: false },
  ])('retries a failure with status $status: $retries', ({ status, retries }) => {
    const retry = createQueryClient(() => {}).getDefaultOptions().queries?.retry
    if (typeof retry !== 'function') {
      throw new Error('retry is not a function')
    }

    expect(retry(0, failure(status))).toBe(retries)
    expect(retry(1, failure(status))).toBe(retries)
    expect(retry(2, failure(status))).toBe(false)
  })
})
