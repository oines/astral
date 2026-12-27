import { expect, it, vi } from 'vitest'
import { listAgents, fileContent } from '@astral/sdk'
import { client } from '@astral/sdk/client'
import { createConnection } from './connection'
import { useAuthAPI } from './lib/auth'
import { fileURL } from './lib/api'

it('applies one scoped base and credential policy to the SDK, auth, files, native links and SSE', async () => {
  const original = client.getConfig()
  const baseURL = 'https://gateway.test/workspace/red'
  const requests: Request[] = []
  const eventSource = vi.fn(() => new EventTarget() as EventSource)
  const { connection, close } = createConnection({
    baseURL: baseURL + '/', credentials: 'include', eventSource,
    resourceURL: url => url + '&ticket=short-lived',
    fetch: async (input, init) => {
      requests.push(new Request(input, init))
      return Response.json([])
    },
  }, vi.fn())
  await listAgents(connection.sdk)
  await useAuthAPI(connection).status()
  await fileContent({ ...connection.sdk, path: { id: 'f' }, query: { session_id: 's' }, parseAs: 'blob' })
  expect(requests.map(r => r.url)).toEqual([
    baseURL + '/api/v1/agents', baseURL + '/auth/status', baseURL + '/api/v1/files/f/content?session_id=s',
  ])
  expect(requests.every(r => r.credentials === 'include')).toBe(true)
  expect(connection.resource(fileURL('f', 's'))).toBe(baseURL + '/api/v1/files/f/content?session_id=s&download=false&ticket=short-lived')
  connection.events('/api/v1/sessions/s/events')
  expect(eventSource).toHaveBeenCalledWith(baseURL + '/api/v1/sessions/s/events', { withCredentials: true })
  expect(client.getConfig()).toEqual(original)
  close()
})

it('invalidates only the failed workspace and suppresses responses after unmount', async () => {
  const left = vi.fn(), right = vi.fn()
  let respond!: (response: Response) => void
  const red = createConnection({ baseURL: 'https://gateway.test/red', fetch: async () => Response.json({}, { status: 401 }) }, left)
  const blue = createConnection({ baseURL: 'https://gateway.test/blue', fetch: () => new Promise<Response>(resolve => { respond = resolve }) }, right)
  await listAgents({ ...red.connection.sdk, throwOnError: false })
  expect(left).toHaveBeenCalledOnce()
  expect(right).not.toHaveBeenCalled()
  const pending = listAgents({ ...blue.connection.sdk, throwOnError: true })
  await vi.waitFor(() => expect(respond).toBeTypeOf('function'))
  blue.close()
  respond(Response.json({}, { status: 401 }))
  await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
  expect(right).not.toHaveBeenCalled()
  expect(() => blue.connection.events('/events')).toThrow()
  red.close()
})
