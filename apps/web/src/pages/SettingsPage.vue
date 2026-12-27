<script setup lang="ts">
import { useAstralConnection } from '../connection'
import { useAstralHost } from '../host'
import { useAstralNavigation } from '../navigation'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onDeactivated, ref, watch } from 'vue'
import { usePreferredReducedMotion } from '@vueuse/core'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { getPreferences } from '@astral/sdk'
import { ArrowLeft, Settings2, Sun, SlidersHorizontal, Github, Globe, Monitor, Bot, HardDrive, Shield, Terminal, AstralLogo, Copy, ChartNoAxesColumn } from '@astral/icons'
import { Button, Select, Switch, SettingsSection, SettingsRow } from '@astral/ui'
import { useAppStore } from '../stores/app'
import { useAction } from '../composables/useAction'
import { useClipboard } from '../composables/useClipboard'
import { useSettingsSave } from '../composables/useSettingsSave'
import { request } from '../lib/api'
import ModelsSettings from '../components/settings/ModelsSettings.vue'
import ComputersSettings from '../components/settings/ComputersSettings.vue'
import AgentsSettings from '../components/settings/AgentsSettings.vue'
import SearchSettings from '../components/settings/SearchSettings.vue'
import BotSettingsNav from '../components/settings/BotSettingsNav.vue'
import SettingsFeedback from '../components/settings/SettingsFeedback.vue'
import NetworkSettings from '../components/settings/NetworkSettings.vue'
import AuthSettings from '../components/settings/AuthSettings.vue'
import DesktopUpdates from '../components/settings/DesktopUpdates.vue'
import TimezonePicker from '../components/settings/TimezonePicker.vue'
import StorageSettings from '../components/settings/StorageSettings.vue'
const connectionConfig = useAstralConnection()
const { sdk } = connectionConfig
const nav = useAstralNavigation()
const host = useAstralHost()
const { features } = host
const app = useAppStore()
const route = useRoute()
const { t } = useI18n()
const action = useAction()
const { copy } = useClipboard()
const saves = useSettingsSave()
function hasSection(page: string) {
  if (page === 'computers') return features.computers
  if (page === 'search') return features.search
  if (page === 'security') return !host.identity
  return true
}
function activeSection() {
  const page = route.params.section
  return typeof page === 'string' && hasSection(page) ? page : 'general'
}
const section = ref(activeSection())
watch(() => route.path, path => { if (nav.inSettings(path)) section.value = activeSection() })
const panes = { models: ModelsSettings, usage: defineAsyncComponent(() => import('../components/settings/usage/UsageSettings.vue')), computers: host.computers ?? ComputersSettings, agents: AgentsSettings, search: SearchSettings, storage: StorageSettings }
const activeComponent = computed(() => panes[section.value as keyof typeof panes])
const currentBot = computed(() => section.value === 'agents' ? app.agents.find(a => a.id === route.query.agent) : undefined)
const scroll = ref<HTMLElement>()
const content = ref<HTMLElement>()
const navigation = ref<HTMLElement>()
watch([navigation, section], ([nav]) => {
  // Keep the selected tab in view when settings navigation becomes horizontal.
  if (nav && nav.scrollWidth > nav.clientWidth) {
    nav.querySelector('.selected')?.scrollIntoView({ inline: 'nearest', block: 'nearest' })
  }
}, { flush: 'post' })
const reducedMotion = usePreferredReducedMotion()
let reveal: Animation | undefined
function cancelReveal() { reveal?.cancel(); reveal = undefined }
onBeforeUnmount(cancelReveal)
onDeactivated(cancelReveal)
watch(reducedMotion, cancelReveal)
const scrollPositions: Record<string, number> = {}
watch(() => route.fullPath, async (next, previous) => {
  if (!nav.inSettings(next)) return
  scrollPositions[previous] = scroll.value?.scrollTop || 0
  await nextTick()
  if (scroll.value) scroll.value.scrollTop = scrollPositions[next] || 0
  cancelReveal()
  if (reducedMotion.value !== 'reduce') {
    reveal = content.value?.animate([{ opacity: 0, transform: 'translateY(4px)' }, { opacity: 1, transform: 'none' }], { duration: 160, easing: 'cubic-bezier(.2,.8,.2,1)' })
  }
})
async function copyDiagnostics() { if (await copy(JSON.stringify({ version: app.data?.version, host: app.data?.host, computers: app.computers.map(c => ({ name: c.name, online: c.online, error: c.last_error })) }, null, 2))) action.success.value = t('copied') }
const links = ([
  ['general', 'general', Settings2], ['appearance', 'appearance', Sun], ['models', 'models', SlidersHorizontal], ['usage', 'modelUsage', ChartNoAxesColumn], ['search', 'webSearch', Globe], ['computers', 'computers', Monitor], ['agents', 'agents', Bot], ['storage', 'storage', HardDrive], ['security', 'security', Shield], ['advanced', 'advanced', Terminal],
] as const).filter(([path]) => hasSection(path))
watch(section, () => { action.success.value = ''; action.error.value = '' })
const title = computed(() => links.find(l => l[0] === section.value)?.[1] || 'general')
const desktop = Boolean(window.astralDesktop)
async function setPreference(patch: Parameters<typeof app.preferences>[0]) {
  const field = Object.keys(patch)[0] || 'preferences'
  await saves.run('preferences', field, {
    write: () => app.preferences(patch),
    reconcile: async () => {
      const current = await request(getPreferences(sdk))
      await app.refresh().catch(() => undefined)
      return Object.entries(patch).every(([key, value]) => (key === 'timezone' ? current.timezone || '' : current[key as keyof typeof current]) === value) ? 'applied' : 'not-applied'
    },
  }, Object.values(patch)[0])
}
</script>
<template>
  <div class="settings-layout">
    <slot
      name="navigation"
      :section="section"
      :bot="currentBot"
    >
      <BotSettingsNav
        v-if="currentBot"
        :bot="currentBot"
      />
      <aside
        v-else
        class="settings-nav"
      >
        <RouterLink
          :to="app.lastChatPath"
          class="settings-back"
        >
          <ArrowLeft />{{ t('back') }}
        </RouterLink>
        <h1>{{ t('settings') }}</h1>
        <nav ref="navigation">
          <template
            v-for="([path, label, icon]) in links"
            :key="path"
          >
            <p
              v-if="path === 'models' || path === 'storage'"
              class="settings-nav-group"
            >
              {{ t(path === 'models' ? 'workspace' : 'application') }}
            </p>
            <RouterLink
              :to="nav.settings(path)"
              :class="{ selected: section === path }"
            >
              <component :is="icon" />{{ t(label) }}
            </RouterLink>
          </template>
        </nav>
      </aside>
    </slot>
    <main
      ref="scroll"
      class="settings-main"
    >
      <div
        ref="content"
        class="settings-content"
      >
        <div
          v-if="section !== 'models' && section !== 'storage' && section !== 'usage' && !currentBot"
          class="settings-title"
        >
          <h1>{{ t(title) }}</h1><span
            v-if="action.success.value"
            class="settings-saved"
            role="status"
          >{{ action.success.value }}</span>
        </div>
        <p
          v-if="action.error.value"
          class="error-box"
        >
          {{ action.error.value }}
        </p>
        <KeepAlive>
          <component
            :is="activeComponent"
            v-if="activeComponent"
            :key="section"
          />
        </KeepAlive>
        <div
          v-if="section === 'general'"
          class="settings-sections"
        >
          <SettingsSection :title="t('dateAndTime')">
            <SettingsRow
              :label="t('timezone')"
              :description="t('timezoneHint')"
            >
              <TimezonePicker
                :model-value="saves.value('preferences/timezone', app.data?.preferences.timezone || '')"
                :system="app.data?.timezone.system || 'UTC'"
                @update:model-value="setPreference({ timezone: $event })"
              />
            </SettingsRow>
            <SettingsFeedback scope="preferences/timezone" />
          </SettingsSection>
          <SettingsSection
            v-if="desktop"
            :title="t('application')"
          >
            <SettingsRow
              :label="t('loginStart')"
            >
              <Switch
                :model-value="saves.value('preferences/login_start', app.data?.preferences.login_start)"
                :label="t('loginStart')"
                @update:model-value="setPreference({ login_start: $event })"
              />
            </SettingsRow>
            <SettingsRow
              :label="t('keepRunning')"
            >
              <Switch
                :model-value="saves.value('preferences/keep_running', app.data?.preferences.keep_running)"
                :label="t('keepRunning')"
                @update:model-value="setPreference({ keep_running: $event })"
              />
            </SettingsRow>
            <SettingsFeedback :scope="['preferences/login_start', 'preferences/keep_running']" />
          </SettingsSection>
          <SettingsSection
            :title="t('inputDefault')"
            :description="t('runningInputScope')"
          >
            <label
              v-for="choice in [{ value: 'follow_up', label: 'followUp', hint: 'followUpHint' }, { value: 'steer', label: 'steer', hint: 'steerHint' }]"
              :key="choice.value"
              class="settings-choice"
            >
              <input
                type="radio"
                name="running-input"
                :checked="saves.value('preferences/running_input', app.data?.preferences.running_input) === choice.value"
                @change="setPreference({ running_input: choice.value })"
              >
              <span><strong>{{ t(choice.label) }}</strong><small>{{ t(choice.hint) }}</small></span>
            </label>
            <SettingsFeedback scope="preferences/running_input" />
          </SettingsSection>
        </div>
        <div
          v-else-if="section === 'appearance'"
          class="settings-sections"
        >
          <SettingsSection :title="t('interface')">
            <SettingsRow
              :label="t('theme')"
            >
              <Select
                :model-value="saves.value('preferences/theme', app.data?.preferences.theme)"
                :label="t('theme')"
                :options="[{ value: 'system', label: t('system') }, { value: 'light', label: t('light') }, { value: 'dark', label: t('dark') }]"
                @update:model-value="setPreference({ theme: $event })"
              />
            </SettingsRow>
            <SettingsRow
              :label="t('language')"
            >
              <Select
                :model-value="saves.value('preferences/language', app.data?.preferences.language)"
                :label="t('language')"
                :options="[{ value: 'zh', label: '简体中文' }, { value: 'en', label: 'English' }]"
                @update:model-value="setPreference({ language: $event })"
              />
            </SettingsRow>
            <SettingsFeedback :scope="['preferences/theme', 'preferences/language']" />
          </SettingsSection>
        </div>
        <div
          v-else-if="section === 'security' && !host.identity"
          class="settings-sections"
        >
          <NetworkSettings />
          <AuthSettings />
        </div>
        <div
          v-else-if="section === 'advanced'"
          class="settings-sections"
        >
          <SettingsSection>
            <div class="about-identity">
              <AstralLogo lockup /><p class="muted">
                {{ t('versionLabel') }} {{ app.data?.version }}
              </p>
              <div class="row about-links">
                <a
                  href="https://astral.oines.dev/"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="button button-secondary button-small"
                ><Globe aria-hidden="true" />{{ t('officialWebsite') }}</a>
                <a
                  href="https://github.com/oines/astral"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="button button-secondary button-small"
                ><Github aria-hidden="true" />GitHub</a>
              </div>
              <p class="muted">
                {{ t('licenseLabel') }}
                <a
                  href="https://github.com/oines/astral/blob/main/LICENSE"
                  target="_blank"
                  rel="noopener noreferrer"
                >AGPLv3</a>
              </p>
            </div>
          </SettingsSection>
          <DesktopUpdates v-if="!host.identity" />
          <SettingsSection :title="t('diagnostics')">
            <SettingsRow
              :label="t('copyDiagnostics')"
              :description="t('diagnosticsHint')"
            >
              <Button
                :busy="action.busy.value"
                @click="copyDiagnostics"
              >
                <Copy />{{ t('copy') }}
              </Button>
            </SettingsRow>
          </SettingsSection>
          <p
            v-if="features.computers && (app.data?.host.local_error || app.data?.host.container_error)"
            class="error-box"
          >
            {{ app.data.host.local_error || app.data.host.container_error }}
          </p>
          <RouterLink
            v-if="features.computers && (app.data?.host.local_error || app.data?.host.container_error)"
            :to="nav.settings('computers')"
            class="small"
          >
            {{ t('manageComputers') }}
          </RouterLink>
          <SettingsSection :title="t('developerResources')">
            <SettingsRow
              :label="t('apiReference')"
            >
              <a
                :href="connectionConfig.resource('/openapi.json')"
                target="_blank"
                class="button button-secondary button-small"
              >OpenAPI</a>
            </SettingsRow>
          </SettingsSection>
        </div>
      </div>
    </main>
  </div>
</template>
