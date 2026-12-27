import { hasInjectionContext, inject, type InjectionKey } from 'vue'
import type { RouteRecordRaw } from 'vue-router'

export interface AstralPaths {
  home: string
  sessions: string
  schedules: string
  settings: string
}

export function navigation(paths: Partial<AstralPaths> = {}) {
  const root = { home: '/', sessions: '/sessions', schedules: '/schedules', settings: '/settings', ...paths }
  return {
    home: root.home,
    sessions: root.sessions,
    schedules: root.schedules,
    session: (id: string) => `${root.sessions}/${encodeURIComponent(id)}`,
    settings: (section: string) => `${root.settings}/${section}`,
    inSettings: (path: string) => path === root.settings || path.startsWith(root.settings + '/'),
  }
}
export const navigationKey: InjectionKey<ReturnType<typeof navigation>> = Symbol('Astral navigation')
const defaults = navigation()
export function useAstralNavigation() {
  return hasInjectionContext() ? inject(navigationKey, defaults) : defaults
}

export function astralRoutes(paths: Partial<AstralPaths> = {}): RouteRecordRaw[] {
  const nav = navigation(paths)
  const chat = () => import('./pages/ChatPage.vue')
  return [
    { path: nav.home, component: chat },
    { path: `${nav.sessions}/:id`, component: chat },
    { path: nav.schedules, component: chat },
    { path: nav.settings(':section?'), component: () => import('./pages/SettingsPage.vue') },
  ]
}
