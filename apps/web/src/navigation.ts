import { computed, hasInjectionContext, inject, type InjectionKey } from 'vue'
import { useRoute, type RouteRecordRaw } from 'vue-router'
import { useAstralHost } from './host'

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

// Keep navigation and the content pane in sync, including old deep links.
export function useBotSettingsTab() {
  const route = useRoute()
  const { features } = useAstralHost()
  const platform = computed(() => {
    if (!features.channels) return ''
    const { platform, tab } = route.query
    return typeof platform === 'string' ? platform : tab === 'channels' ? 'telegram' : ''
  })
  const computersPage = computed(() => features.computers && route.query.tab === 'computers' && !platform.value)
  return { platform, computersPage }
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
