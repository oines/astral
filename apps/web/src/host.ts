import { hasInjectionContext, inject, type Component, type InjectionKey } from 'vue'
import type { BootstrapResponse } from '@astral/sdk'
import type { Agent } from './lib/types'

/** The identity only controls the UI lifetime. The server authorizes every request. */
export interface HostIdentity {
  workspace: string
  user: string
}

const defaults = {
  schedules: true, wakeEndpoints: true, computers: true, files: true, diagnostics: true,
  channels: true, search: true, botTokens: true, acpTokens: true,
}

export interface AstralHost {
  /** Built-in views and their subscriptions. Files follow computers unless explicitly set. */
  features?: Partial<typeof defaults>
  identity?: HostIdentity
  onUnauthorized?: () => void
  onboarding?: (workspace: BootstrapResponse) => boolean
  createBot?: (input: Agent) => Promise<Agent>
  deleteBot?: (bot: Agent) => Promise<void>
  /** Replace the computer management settings panel. */
  computers?: Component
}

export function resolveHost(host: AstralHost) {
  const features = { ...defaults, ...host.features }
  features.files = host.features?.files ?? features.computers
  return { ...host, features }
}

export const hostKey: InjectionKey<ReturnType<typeof resolveHost>> = Symbol('Astral host')
const standalone = resolveHost({})
export function useAstralHost() {
  return hasInjectionContext() ? inject(hostKey, standalone) : standalone
}

export function useStorageKey() { return storageKey(useAstralHost().identity) }
export function storageKey(identity?: HostIdentity) {
  const prefix = identity ? `astral:${JSON.stringify([identity.workspace, identity.user])}:` : ''
  return (key: string) => prefix + key
}
