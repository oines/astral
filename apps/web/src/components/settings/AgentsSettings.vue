<script setup lang="ts">
import { useAstralConnection } from '../../connection'
import { useAstralNavigation, useBotSettingsTab } from '../../navigation'
import { computed, onActivated, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useQuery } from '@pinia/colada'
import { listSearchProvidersQuery } from '@astral/sdk/colada'
import { deleteAgent, listAgents, saveAgent } from '@astral/sdk'
import { Button, Modal, Select, Switch, SettingsRow, SettingsSection } from '@astral/ui'
import { ChevronRight, Plus, Search } from '@astral/icons'
import { useI18n } from 'vue-i18n'
import type { Agent } from '../../lib/types'
import { request } from '../../lib/api'
import { computerSummary } from '../../lib/computer-info'
import ModelSelection from '../ModelSelection.vue'
import type { ModelSelection as Selection } from '../../lib/model-reasoning'
import { useAction } from '../../composables/useAction'
import { useSettingsSave } from '../../composables/useSettingsSave'
import { useAppStore } from '../../stores/app'
import ChannelsSettings from './ChannelsSettings.vue'
import SettingsFeedback from './SettingsFeedback.vue'
import SettingsText from './SettingsText.vue'
import BotModelPriority from './BotModelPriority.vue'
import BotACPAccess from './BotACPAccess.vue'
import { useAstralHost } from '../../host'
import BotForm from './BotForm.vue'
const host = useAstralHost()
const { features } = host
const { sdk } = useAstralConnection()
const nav = useAstralNavigation()

const { t } = useI18n()
const app = useAppStore()
onActivated(() => { void app.refresh().catch(() => undefined) })
const route = useRoute()
const router = useRouter()
const action = useAction()
const saves = useSettingsSave()
const searches = features.search ? useQuery(listSearchProvidersQuery(sdk)) : undefined
const selected = computed(() => app.agents.find(a => a.id === route.query.agent))
const resource = computed(() => `agent:${selected.value?.id || ''}`)
const selectedSearch = computed(() => saves.value(`${resource.value}/search`, selected.value?.search_provider_id || ''))
const handoffScope = computed(() => `${resource.value}/handoff`)
const intelligentUIScope = computed(() => `${resource.value}/intelligent-ui`)
const workGraphScope = computed(() => `${resource.value}/work-graph`)
const searchOptions = computed(() => {
  const options = [{ value: '', label: t('notEnabled') }, ...(searches?.data.value || []).map(p => ({ value: p.id, label: p.name }))]
  return selectedSearch.value && searches?.data.value && !options.some(option => option.value === selectedSearch.value)
    ? [{ value: selectedSearch.value, label: t('searchUnavailable'), disabled: true }, ...options] : options
})
const personaKey = computed(() => `${resource.value}/persona`)
const persona = computed({
  get: () => saves.drafts[personaKey.value] ?? selected.value?.persona ?? '',
  set: value => { saves.drafts[personaKey.value] = value },
})
const personaChanged = computed(() => persona.value !== (selected.value?.persona || ''))
watch(() => [selected.value?.id, selected.value?.persona], () => {
  if (saves.drafts[personaKey.value] === (selected.value?.persona || '')) delete saves.drafts[personaKey.value]
})
const { platform, computersPage } = useBotSettingsTab()
const creating = ref(false)
const deleting = ref<Agent>()
const search = ref('')
const visibleAgents = computed(() => app.agents.filter(a => a.name.toLocaleLowerCase().includes(search.value.toLocaleLowerCase())))
const computers = computed(() => app.computers.filter(c => !c.temporary && (!c.revoked || selected.value?.allowed_computers?.includes(c.id))))
const allowedComputers = computed(() => app.computers.filter(c => !c.temporary && !c.revoked && selected.value?.allowed_computers?.includes(c.id)))

function newBot() { action.error.value = ''; creating.value = true }
function openAgent(id: string) { void router.push({ path: nav.settings('agents'), query: { agent: id } }) }
async function latest(id: string) {
  const value = (await request(listAgents(sdk))).find(a => a.id === id)
  if (!value) throw { code: 'not_found', message: t('botMissing') }
  return value
}
async function update(id: string, field: string, patch: Partial<Agent> | ((agent: Agent) => Partial<Agent>), intent?: unknown, matches?: (agent: Agent) => boolean) {
  let applied: Partial<Agent> | undefined
  return saves.run(`agent:${id}`, field, {
    write: async () => {
      const current = await latest(id)
      applied = typeof patch === 'function' ? patch(current) : patch
      if (Object.entries(applied).some(([key, value]) => JSON.stringify(current[key as keyof Agent]) !== JSON.stringify(value))) saves.confirmAgent(await request(saveAgent({ ...sdk, body: { ...current, ...applied } })))
      await app.refresh().catch(() => undefined)
    },
    reconcile: async () => {
      const current = await latest(id)
      saves.confirmAgent(current)
      await app.refresh().catch(() => undefined)
      return (matches ? matches(current) : applied && Object.entries(applied).every(([key, value]) => JSON.stringify(current[key as keyof Agent] ?? '') === JSON.stringify(value ?? ''))) ? 'applied' : 'not-applied'
    },
  }, intent)
}
function setWorkGraph(id: string, enabled: boolean) {
  // The server omits false so that pre-existing Bots start enabled.
  return update(id, 'work-graph', { work_graph_disabled: !enabled }, enabled, current => !current.work_graph_disabled === enabled)
}
function permission(id: string, computerID: string, enabled: boolean) {
  return update(id, `computer:${computerID}`, current => ({
    allowed_computers: enabled ? [...new Set([...(current.allowed_computers || []), computerID])] : (current.allowed_computers || []).filter(value => value !== computerID),
    ...(!enabled && current.default_computer_id === computerID ? { default_computer_id: '' } : {}),
  }), enabled, current => !!current.allowed_computers?.includes(computerID) === enabled && (enabled || current.default_computer_id !== computerID))
}
function modelSelection(kind: 'default' | 'probe'): Selection {
  const bot = selected.value
  return saves.value(`${resource.value}/${kind}-model`, { profile_id: (kind === 'default' ? bot?.default_model_id : bot?.probe_model_id) || '', reasoning: kind === 'default' ? bot?.default_reasoning : bot?.probe_reasoning })
}
function updateModel(kind: 'default' | 'probe', selection: Selection) {
  if (!selected.value) return
  return update(selected.value.id, `${kind}-model`, kind === 'default'
    ? { default_model_id: selection.profile_id, default_reasoning: selection.reasoning }
    : { probe_model_id: selection.profile_id, probe_reasoning: selection.reasoning }, selection)
}
function applyPersona() {
  if (!selected.value) return
  const value = persona.value.trim() ? persona.value : ''
  persona.value = value
  return update(selected.value.id, 'persona', { persona: value })
}
async function create(input: Agent) {
  await action.run(async () => {
    if (!creating.value) return
    const bot = host.createBot ? await host.createBot(input) : await request(saveAgent({ ...sdk, body: input }))
    creating.value = false
    await app.refresh()
    openAgent(bot.id)
  })
}
async function remove() {
  const bot = deleting.value
  if (!bot || action.busy.value) return
  await action.run(async () => {
    if (host.deleteBot) await host.deleteBot(bot)
    else await request(deleteAgent({ ...sdk, path: { id: bot.id }, query: { revision: bot.revision } }))
    app.forgetAgent(bot.id)
    for (const key of Object.keys(saves.drafts)) if (key.startsWith(`agent:${bot.id}/`)) delete saves.drafts[key]
    deleting.value = undefined
    await app.refresh().catch(() => undefined)
    await router.push(nav.settings('agents'))
  })
}
function preventDeleteDismiss(event: Event) { if (action.busy.value) event.preventDefault() }
</script>
<template>
  <div class="settings-sections bot-settings">
    <template v-if="!selected">
      <p
        v-if="route.query.agent"
        class="error-box"
        role="alert"
      >
        {{ t('botMissing') }}
      </p>
      <div class="settings-toolbar">
        <div class="search-input">
          <Search /><input
            v-model="search"
            :placeholder="t('settingsSearchBots')"
            :aria-label="t('settingsSearchBots')"
          >
        </div>
        <Button
          size="small"
          @click="newBot"
        >
          <Plus />{{ t('newAgent') }}
        </Button>
      </div>
      <div
        v-if="app.agents.length"
        class="resource-list"
      >
        <button
          v-for="bot in visibleAgents"
          :key="bot.id"
          type="button"
          class="resource-row"
          @click="openAgent(bot.id)"
        >
          <span class="agent-avatar">{{ bot.avatar || bot.name.slice(0, 1) }}</span><span><strong>{{ bot.name }}</strong><small>{{ app.models.find(m => m.id === bot.default_model_id)?.name || t(bot.default_model_id ? 'modelUnavailable_model_missing' : 'agentNoModel') }}</small></span><ChevronRight />
        </button>
        <p
          v-if="!visibleAgents.length"
          class="empty"
        >
          {{ t('agentsNoMatch') }}
        </p>
      </div>
      <div
        v-else
        class="empty-state"
      >
        <strong>{{ t('noAgents') }}</strong><p>{{ t('noAgentsHint') }}</p><Button
          variant="primary"
          @click="newBot"
        >
          {{ t('newAgent') }}
        </Button>
      </div>
    </template>
    <template v-else-if="!platform">
      <div class="settings-title">
        <h1>{{ t(computersPage ? 'botComputerPermissions' : 'botBasics') }}</h1>
      </div>
      <template v-if="!computersPage">
        <SettingsSection :title="t('botIdentity')">
          <SettingsRow :label="t('name')">
            <SettingsText
              :value="selected.name"
              :draft-key="`${resource}/name`"
              :label="t('name')"
              required
              @commit="update(selected!.id, 'name', { name: $event })"
            />
          </SettingsRow>
          <SettingsRow
            :label="t('avatar')"
            :description="t('botAvatarHint')"
          >
            <div class="avatar-control">
              <span class="agent-avatar">{{ selected.avatar || selected.name.slice(0, 1) }}</span><SettingsText
                :value="selected.avatar || ''"
                :draft-key="`${resource}/avatar`"
                :label="t('avatar')"
                :maxlength="8"
                :placeholder="selected.name.slice(0, 1)"
                @commit="update(selected!.id, 'avatar', { avatar: $event })"
              />
            </div>
          </SettingsRow>
          <SettingsFeedback :scope="[`${resource}/name`, `${resource}/avatar`]" />
        </SettingsSection>
        <SettingsSection
          :title="t('botPersona')"
          :description="t('botPersonaHint')"
        >
          <div class="settings-long-text">
            <textarea
              v-model="persona"
              :aria-label="t('botPersona')"
              rows="7"
            />
          </div>
          <div class="settings-submit-row">
            <p>{{ t('botPersonaScope') }}</p>
            <Button
              :disabled="!personaChanged || saves.state(personaKey).status === 'saving' || saves.state(personaKey).status === 'uncertain'"
              @click="applyPersona"
            >
              {{ t('applyBotPersona') }}
            </Button>
          </div>
          <SettingsFeedback
            :scope="personaKey"
            :retry="applyPersona"
          />
        </SettingsSection>
        <SettingsSection :title="t('botModelSettings')">
          <BotModelPriority
            :key="selected.id"
            :agent="selected"
          />
          <SettingsRow
            :label="t('botHandoff')"
            :description="t('botHandoffHint')"
          >
            <Switch
              :model-value="saves.value(handoffScope, selected.handoff_enabled ?? false)"
              :label="t('botHandoff')"
              :disabled="saves.state(handoffScope).status === 'uncertain'"
              @update:model-value="update(selected!.id, 'handoff', { handoff_enabled: $event }, $event)"
            />
          </SettingsRow>
          <SettingsFeedback :scope="handoffScope" />
          <SettingsRow :label="t('botIntelligentUI')">
            <Switch
              :model-value="saves.value(intelligentUIScope, selected.intelligent_ui_enabled ?? false)"
              :label="t('botIntelligentUI')"
              :disabled="saves.state(intelligentUIScope).status === 'uncertain'"
              @update:model-value="update(selected!.id, 'intelligent-ui', { intelligent_ui_enabled: $event }, $event)"
            />
          </SettingsRow>
          <SettingsFeedback :scope="intelligentUIScope" />
          <template v-if="app.data?.work_graph">
            <SettingsRow
              :label="t('work.name')"
              :description="t('botWorkGraphHint')"
            >
              <Switch
                :model-value="saves.value(workGraphScope, !selected.work_graph_disabled)"
                :label="t('work.name')"
                :disabled="saves.state(workGraphScope).status === 'uncertain'"
                @update:model-value="setWorkGraph(selected!.id, $event)"
              />
            </SettingsRow>
            <SettingsFeedback :scope="workGraphScope" />
          </template>
          <SettingsRow
            :label="t('probeModel')"
            :description="t('probeModelHint')"
          >
            <ModelSelection
              :model-value="modelSelection('probe').profile_id"
              :reasoning="modelSelection('probe').reasoning"
              :label="t('probeModel')"
              :empty-label="t('followSessionModel')"
              :busy="saves.state(`${resource}/probe-model`).status === 'saving'"
              @select="updateModel('probe', $event)"
            />
          </SettingsRow>
          <div class="settings-group-footer">
            <RouterLink
              v-if="host.settings.includes('models')"
              :to="nav.settings('models')"
              class="settings-inline-link"
            >
              {{ t('manageModels') }}<ChevronRight />
            </RouterLink><SettingsFeedback :scope="`${resource}/probe-model`" />
          </div>
        </SettingsSection>
        <SettingsSection
          v-if="features.search"
          :title="t('botSearchSettings')"
        >
          <SettingsRow
            :label="t('searchServices')"
          >
            <Select
              :model-value="selectedSearch"
              :label="t('webSearch')"
              :options="searchOptions"
              @update:model-value="update(selected!.id, 'search', { search_provider_id: $event }, $event)"
            />
          </SettingsRow>
          <div class="settings-group-footer">
            <RouterLink
              v-if="host.settings.includes('search')"
              :to="nav.settings('search')"
              class="settings-inline-link"
            >
              {{ t('manageSearchServices') }}<ChevronRight />
            </RouterLink><SettingsFeedback :scope="`${resource}/search`" />
          </div>
        </SettingsSection>
        <BotACPAccess
          v-if="features.botTokens || features.acpTokens"
          :key="selected.id"
          :agent-id="selected.id"
        />
        <SettingsSection>
          <SettingsRow
            :label="t('deleteAgent')"
            :description="t('deleteAgentHint')"
          >
            <Button
              variant="danger"
              size="small"
              @click="action.error.value = ''; deleting = { ...selected }"
            >
              {{ t('delete') }}
            </Button>
          </SettingsRow>
        </SettingsSection>
      </template>
      <template v-else>
        <SettingsSection>
          <SettingsRow
            :label="t('defaultComputer')"
            :description="t('defaultComputerHint')"
          >
            <Select
              :model-value="saves.value(`${resource}/default-computer`, selected.default_computer_id || '')"
              :label="t('defaultComputer')"
              :options="[{ value: '', label: t('noDefaultComputer') }, ...allowedComputers.map(c => ({ value: c.id, label: c.name }))]"
              @update:model-value="update(selected!.id, 'default-computer', { default_computer_id: $event }, $event)"
            />
          </SettingsRow>
          <SettingsFeedback :scope="`${resource}/default-computer`" />
        </SettingsSection>
        <SettingsSection
          :title="t('allowedComputers')"
          :description="t('computerPermissionsHint')"
        >
          <SettingsRow
            v-for="computer in computers"
            :key="computer.id"
            :label="computer.name"
            :description="computerSummary(computer, t)"
          >
            <span
              class="settings-inline-status"
              :class="{ 'danger-text': computer.revoked }"
            >{{ t(computer.revoked ? 'revoked' : computer.online ? 'online' : 'offline') }}</span>
            <Switch
              :model-value="saves.value(`${resource}/computer:${computer.id}`, !!selected.allowed_computers?.includes(computer.id))"
              :disabled="computer.revoked && !selected.allowed_computers?.includes(computer.id)"
              :label="t('grantComputer', { name: computer.name })"
              @update:model-value="permission(selected!.id, computer.id, $event)"
            />
          </SettingsRow>
          <p
            v-if="!computers.length"
            class="empty"
          >
            {{ t('noComputers') }}
          </p>
          <SettingsFeedback
            :scope="computers.map(c => `${resource}/computer:${c.id}`)"
            :saving="t('grantingAccess')"
          />
        </SettingsSection>
        <SettingsSection v-if="host.settings.includes('computers')">
          <SettingsRow
            :label="t('manageComputerConnections')"
          >
            <RouterLink
              :to="nav.settings('computers')"
              class="button button-secondary"
            >
              {{ t('manageComputers') }}<ChevronRight />
            </RouterLink>
          </SettingsRow>
        </SettingsSection>
      </template>
    </template>
    <KeepAlive>
      <ChannelsSettings
        v-if="selected && platform"
        :agent-i-d="selected.id"
        :platform="platform"
      />
    </KeepAlive>
    <Modal
      :open="!!deleting"
      :title="t('deleteAgent')"
      :description="t('deleteAgentConfirm', { name: deleting?.name || '' })"
      @update:open="value => { if (!value && !action.busy.value) deleting = undefined }"
      @interact-outside="preventDeleteDismiss"
      @escape-key-down="preventDeleteDismiss"
    >
      <p
        v-if="action.error.value"
        class="error-box"
        role="alert"
      >
        {{ action.error.value }}
      </p>
      <div class="form-footer">
        <Button
          autofocus
          :disabled="action.busy.value"
          @click="deleting = undefined"
        >
          {{ t('cancel') }}
        </Button>
        <Button
          variant="danger"
          :busy="action.busy.value"
          @click="remove"
        >
          {{ t('delete') }}
        </Button>
      </div>
    </Modal>
    <Modal
      :open="!!creating"
      :title="t('newAgent')"
      @update:open="value => { if (!value) creating = false }"
    >
      <BotForm
        v-if="creating"
        :busy="action.busy.value"
        :error="action.error.value"
        @submit="create"
        @cancel="creating = false"
      />
    </Modal>
  </div>
</template>
