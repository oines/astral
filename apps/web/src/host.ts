import { hasInjectionContext, inject, type Component, type InjectionKey } from 'vue'
import type { BootstrapResponse } from '@astral/sdk'
import type { Agent } from './lib/types'

/** The identity only controls the UI lifetime. The server authorizes every request. */
export interface HostIdentity {
  workspace: string
  user: string
}

export interface AstralHost {
  identity?: HostIdentity
  onUnauthorized?: () => void
  onboarding?: (workspace: BootstrapResponse) => boolean
  createBot?: (input: Agent) => Promise<Agent>
  deleteBot?: (bot: Agent) => Promise<void>
  /** Replace the computer management settings panel. */
  computers?: Component
}

export const hostKey: InjectionKey<AstralHost> = Symbol('Astral host')
export function useAstralHost(): AstralHost {
  return hasInjectionContext() ? inject(hostKey, {}) : {}
}

export function useStorageKey() { return storageKey(useAstralHost().identity) }
export function storageKey(identity?: HostIdentity) {
  const prefix = identity ? `astral:${JSON.stringify([identity.workspace, identity.user])}:` : ''
  return (key: string) => prefix + key
}
