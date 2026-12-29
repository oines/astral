import { hasInjectionContext, inject, type InjectionKey } from 'vue'
import { createClient, type Client } from '@astral/sdk/transport'

export interface ConnectionOptions {
  /** Absolute origin or same-origin mount prefix, without /api/v1. */
  baseURL?: string
  credentials?: RequestCredentials
  fetch?: typeof fetch
  /** Used for hosts with a custom SSE transport, e.g. an authenticated polyfill. */
  eventSource?: (url: string, init: EventSourceInit) => EventSource
  /** Resolve native browser links (images, media, exports, downloads). */
  resourceURL?: (url: string) => string
}

export interface AstralConnection {
  sdk: { client?: Client }
  request: typeof fetch
  events(path: string): EventSource
  resource(path: string): string
  url(path: string): string
  unauthorized(): void
}

// A client belongs to one mounted application. Closing it also cancels requests
// made by async continuations that outlive their original components.
export function createConnection(options: ConnectionOptions, unauthorized: () => void) {
  const baseUrl = (options.baseURL ?? '').replace(/\/+$/, '')
  const { fetch: transport = globalThis.fetch, eventSource, resourceURL } = options
  const url = (path: string) => baseUrl + path
  const credentials = options.credentials ?? 'same-origin'
  const controller = new AbortController()
  const request: typeof fetch = async (input, init) => {
    const signal = init?.signal ?? (input instanceof Request ? input.signal : undefined)
    const lifetime = signal ? AbortSignal.any([signal, controller.signal]) : controller.signal
    lifetime.throwIfAborted()
    const response = await transport(input, { ...init, credentials, signal: lifetime })
    lifetime.throwIfAborted()
    return response
  }
  const client = createClient({ baseUrl, credentials, throwOnError: true, fetch: request })
  client.interceptors.response.use(response => {
    if (response.status === 401 && !controller.signal.aborted) unauthorized()
    return response
  })
  const connection: AstralConnection = {
    sdk: { client }, request, url, unauthorized,
    events(path) {
      controller.signal.throwIfAborted()
      const init = { withCredentials: credentials === 'include' }
      return eventSource ? eventSource(url(path), init) : new EventSource(url(path), init)
    },
    resource(path) { return resourceURL ? resourceURL(url(path)) : url(path) },
  }
  return { connection, close: () => controller.abort() }
}

export const connectionKey: InjectionKey<AstralConnection> = Symbol('Astral connection')

// Leaf components can also be used without the full application factory.
const sameOrigin: AstralConnection = {
  sdk: {}, request: (input, init) => globalThis.fetch(input, init),
  events: path => new EventSource(path), resource: path => path, url: path => path,
  unauthorized: () => window.dispatchEvent(new Event('astral:unauthorized')),
}
export function useAstralConnection(): AstralConnection {
  return hasInjectionContext() ? inject(connectionKey, sameOrigin) : sameOrigin
}
