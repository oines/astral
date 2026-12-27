import { h } from 'vue'
import { createRouter, createWebHistory, type Router } from 'vue-router'
import { createAstralApp, mountAstral, ChatPage, SettingsPage, type AstralOptions, type Bot } from '@astral/web'
import { createClient } from '@astral/sdk/transport'
import '@astral/web/style.css'
import Shell from './Shell.vue'

const features: Record<string, AstralOptions['features']> = {
  red: { wakeEndpoints: false, acpTokens: false, selectComputer: false, inlineFileImages: false },
  blue: { schedules: false, wakeEndpoints: false, computers: false, diagnostics: false, channels: false, search: false, botTokens: false, acpTokens: false },
  green: { schedules: false, files: false },
}

function workspace(workspace: string, router: Router): AstralOptions {
  const baseURL = `/workspace/${encodeURIComponent(workspace)}`
  const client = createClient({ baseUrl: baseURL, throwOnError: true })
  return {
    root: Shell,
    features: features[workspace],
    router,
    paths: { sessions: '/talk', settings: '/manage' },
    identity: { user: 'reader', workspace },
    connection: { baseURL },
    onboarding: data => !data.agents.length,
    computers: () => h('h2', 'Managed computers'),
    async createBot(input) {
      const { data } = await client.post<{ 200: Bot }, never, true>({
        url: '/product/bots', body: input, throwOnError: true,
      })
      return data
    },
    async deleteBot(bot) {
      await client.delete({ url: '/product/bots/{id}', path: { id: bot.id }, throwOnError: true })
    },
  }
}
if (location.search === '?standalone') {
  createAstralApp().mount('#app')
} else {
  const router = createRouter({
    history: createWebHistory(),
    routes: [
      { path: '/', component: ChatPage },
      { path: '/talk/:id', component: ChatPage },
      { path: '/schedules', component: ChatPage },
      { path: '/manage/:section', component: SettingsPage },
    ],
  })
  const picker = document.querySelector<HTMLSelectElement>('#workspace')!
  const app = mountAstral('#app', workspace(picker.value, router))
  picker.onchange = () => app.replace(workspace(picker.value, router))
}
