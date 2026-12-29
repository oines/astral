import { createApp, effectScope, ref, type App, type Component } from 'vue'
import { createPinia, disposePinia } from 'pinia'
import { PiniaColada } from '@pinia/colada'
import { createRouter, createWebHistory, type Router } from 'vue-router'
import AstralRoot from './App.vue'
import { createAstralI18n } from './i18n'
import { createConnection, connectionKey, type ConnectionOptions } from './connection'
import { hostKey, resolveHost, storageKey, type AstralHost } from './host'
import { astralRoutes, navigation, navigationKey, type AstralPaths } from './navigation'
import { useAuthStore } from './stores/auth'
import { clipboardKey } from './composables/useClipboard'
import { createDownloadSource, downloadSourceKey } from './lib/download-source'

export interface AstralOptions extends AstralHost {
  root?: Component
  router?: Router
  paths?: Partial<AstralPaths>
  connection?: ConnectionOptions
  locale?: 'zh' | 'en'
}

/** Install once per Vue app. Every mount owns a distinct authenticated scope. */
export function installAstral(app: App, options: AstralOptions = {}) {
  const pinia = createPinia()
  const paths = navigation(options.paths)
  const ownsRouter = !options.router
  const router = options.router ?? createRouter({
    history: createWebHistory(),
    routes: [...astralRoutes(options.paths), { path: '/:pathMatch(.*)*', redirect: paths.home }],
  })
  const scope = effectScope(true)
  const storage = storageKey(options.identity)
  const lifetime = createConnection(options.connection ?? {}, () => useAuthStore(pinia).invalidate())
  const locale = options.locale ?? localStorage.getItem(storage('astral:language')) ?? 'zh'
  app.provide(connectionKey, lifetime.connection)
  app.provide(navigationKey, paths)
  app.provide(hostKey, resolveHost(options))
  app.provide(clipboardKey, ref<string>())
  app.provide(downloadSourceKey, scope.run(() => createDownloadSource(storage))!)
  app.use(pinia).use(PiniaColada).use(createAstralI18n(locale)).use(router)
  app.onUnmount(() => {
    lifetime.close()
    if (ownsRouter) router.options.history.destroy()
    scope.stop()
    disposePinia(pinia)
  })
}

export function createAstralApp(options: AstralOptions = {}) {
  const app = createApp(options.root ?? AstralRoot)
  installAstral(app, options)
  return app
}

/** Replace the whole identity scope, including KeepAlive, stores and streams. */
export function mountAstral(target: string | Element, options: AstralOptions = {}) {
  let app = createAstralApp(options)
  app.mount(target)
  return {
    replace(next: AstralOptions) {
      app.unmount()
      app = createAstralApp(next)
      app.mount(target)
    },
    unmount: () => app.unmount(),
  }
}
