import { hasInjectionContext, inject, type Component, type InjectionKey } from 'vue'
import type { BootstrapResponse } from '@astral/sdk'
import type { Agent } from './lib/types'

/** The identity only controls the UI lifetime. The server authorizes every request. */
export interface HostIdentity {
  workspace: string
  user: string
}

const defaults = {
  schedules: true, wakeEndpoints: true, computers: true, selectComputer: true,
  files: true, attachments: true, inlineFileImages: true, diagnostics: true,
  channels: true, search: true, botTokens: true, acpTokens: true,
}

const sections = ['general', 'appearance', 'models', 'usage', 'search', 'computers', 'agents', 'storage', 'security', 'advanced'] as const
export type SettingsSectionID = typeof sections[number]
export type PersonalPreferences = Pick<BootstrapResponse['preferences'], 'theme' | 'language' | 'running_input'>

export interface AstralHost {
  /** Files and selection default to computers. Stored attachments default to files. */
  features?: Partial<typeof defaults>
  /** Limit settings navigation and deep links without affecting runtime functionality. */
  settings?: readonly SettingsSectionID[]
  /** Scoped to the current identity. Timezone is always a workspace setting. */
  personalPreferences?: {
    read(): Promise<PersonalPreferences>
    update(patch: Partial<PersonalPreferences>): Promise<PersonalPreferences>
  }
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
  features.selectComputer = host.features?.selectComputer ?? features.computers
  features.files = host.features?.files ?? features.computers
  features.attachments = host.features?.attachments ?? features.files
  const settings = sections.filter(section => {
    if (host.settings && !host.settings.includes(section)) return false
    if (section === 'storage' || section === 'security') return !host.identity
    if (section === 'computers' || section === 'search') return features[section]
    return true
  })
  return { ...host, features, settings }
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
