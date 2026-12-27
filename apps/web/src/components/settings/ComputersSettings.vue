<script setup lang="ts">
import { useAstralConnection } from '../../connection'
import { useAstralHost } from '../../host'
import { useAstralNavigation } from '../../navigation'
import { computed, ref } from 'vue'
import { useQueryCache } from '@pinia/colada'
import { useComputerDirectory } from '../../composables/useDirectory'
import { listComputersQueryKey } from '@astral/sdk/colada'
import { deleteComputer, disconnectTemporaryComputer, revokeComputer, listComputers, updateComputer, type AstralInternalDomainOwnerComputerStatus as OwnerComputerStatus } from '@astral/sdk'
import { Button, Modal, SettingsSection, SettingsRow } from '@astral/ui'
import { ArrowLeft, ChevronRight, Monitor, Plus, Server, Search, Terminal } from '@astral/icons'
import { useI18n } from 'vue-i18n'
import type { Computer } from '../../lib/types'
import { request } from '../../lib/api'
import { computerEnvironment, computerKind, computerStorage, computerSummary, containerIdentity } from '../../lib/computer-info'
import { formatDateTime } from '../../lib/timezone'
import { useAction } from '../../composables/useAction'
import { useSettingsSave } from '../../composables/useSettingsSave'
import SettingsText from './SettingsText.vue'
import SettingsFeedback from './SettingsFeedback.vue'
import { useAppStore } from '../../stores/app'
import { useWakeEndpointStore } from '../../stores/wake-endpoints'
import ResourceDelete from './ResourceDelete.vue'
import AddComputerDialog from './AddComputerDialog.vue'
import CopyValue from '../CopyValue.vue'
import ComputerMaintenance from './ComputerMaintenance.vue'
import ComputerAPIAccessRow from './ComputerAPIAccessRow.vue'
const { sdk } = useAstralConnection()
const nav = useAstralNavigation()
const { settings } = useAstralHost()
const { t, locale } = useI18n()
const app = useAppStore()
const wakeEndpoints = useWakeEndpointStore()
const action = useAction()
const saves = useSettingsSave()
const list = useComputerDirectory()
const cache = useQueryCache()
const search = ref('')
const permanentComputers = computed(() => (list.data.value || []).filter(c => !c.temporary))
const temporaryComputers = computed(() => (list.data.value || []).filter(c => c.temporary && !c.revoked))
const visibleComputers = computed(() => permanentComputers.value.filter(c => `${c.name} ${c.hostname || ''} ${c.container?.name || ''} ${c.container?.host || ''}`.toLocaleLowerCase().includes(search.value.toLocaleLowerCase())).sort((a, b) => Number(a.revoked) - Number(b.revoked) || Number(b.online) - Number(a.online)))
const selectedID = ref('')
const selected = computed(() => permanentComputers.value.find(c => c.id === selectedID.value))
const disconnectingID = ref('')

function temporarySummary(computer: Computer) {
  const time = computer.expires_at
    ? formatDateTime(computer.expires_at, locale.value, app.displayTimezone, { timeStyle: 'short' })
    : '—'
  const sessionTitle = computer.owner_session_id
    ? app.sessions.find(s => s.id === computer.owner_session_id)?.title?.trim()
    : ''
  if (sessionTitle) {
    return t('temporaryComputer.usedInSession', { session: sessionTitle, time })
  }
  return t('temporaryComputer.usedInUnknownSession', { time })
}

async function disconnectTemporary(id: string) {
  if (disconnectingID.value || action.busy.value) return
  disconnectingID.value = id
  try {
    await action.run(async () => {
      await request(disconnectTemporaryComputer({ ...sdk, path: { id } }))
      cache.setQueryData(listComputersQueryKey(sdk), (list.data.value || []).filter(value => value.id !== id))
      await app.refresh().catch(() => undefined)
    })
  } finally {
    disconnectingID.value = ''
  }
}
const adding = ref(false)
const assign = ref(false)
const revoking = ref(false)
const removing = ref(false)
const removalTarget = ref<Computer>()
function edit(computer: Computer) { selectedID.value = computer.id; action.success.value = ''; action.error.value = '' }
function add() { adding.value = true }
async function updateSetting<K extends 'name' | 'computer_api_disabled'>(id: string, field: K, value: NonNullable<Computer[K]>) {
  const matches = (computer: Computer) => (computer[field] ?? false) === value
  const confirm = (computer: OwnerComputerStatus) => saves.confirm(listComputersQueryKey(sdk), {
    ...computer, computer_api_disabled: computer.computer_api_disabled ?? false, connection_ip: computer.connection_ip,
  })
  await saves.run(`computer:${id}`, field, {
    write: async () => {
      const current = (await request(listComputers(sdk))).find(c => c.id === id)
      if (!current) throw { code: 'not_found', message: t('noComputers') }
      confirm(matches(current) ? current : await request(updateComputer({ ...sdk, path: { id }, body: { [field]: value, revision: current.revision } })))
      await app.refresh().catch(() => undefined)
    },
    reconcile: async () => {
      const current = (await request(listComputers(sdk))).find(c => c.id === id)
      if (current) confirm(current)
      await app.refresh().catch(() => undefined)
      return current && matches(current) ? 'applied' : 'not-applied'
    },
  }, value)
}
async function revoke() {
  await action.run(async () => { if (selected.value) await request(revokeComputer({ ...sdk, path: { id: selected.value.id } })); revoking.value = false; await app.refresh() })
}
function confirmRemoval() { if (selected.value?.revoked) { action.error.value = ''; removalTarget.value = { ...selected.value }; removing.value = true } }
async function remove() {
  const computer = removalTarget.value
  if (!computer || action.busy.value) return
  await action.run(async () => {
    await request(deleteComputer({ ...sdk, path: { id: computer.id }, query: { revision: computer.revision } }))
    wakeEndpoints.forgetComputer(computer.id)
    cache.setQueryData(listComputersQueryKey(sdk), (list.data.value || []).filter(value => value.id !== computer.id))
    removing.value = false
    selectedID.value = ''
    await app.refresh().catch(() => undefined)
  })
}
function openAssignment() { assign.value = settings.includes('agents') }
const assigned = computed(() => app.agents.filter(a => a.allowed_computers.includes(selectedID.value)))
</script>
<template>
  <div class="stack">
    <p
      v-if="action.error.value && !adding && !assign && !revoking && !removing"
      class="error-box"
    >
      {{ action.error.value }}
    </p><p
      v-if="action.success.value && !selected"
      class="success-note"
      role="status"
    >
      {{ action.success.value }}
    </p>
    <template v-if="!selected">
      <div class="settings-toolbar">
        <div class="search-input">
          <Search /><input
            v-model="search"
            :placeholder="t('settingsSearchComputers')"
            :aria-label="t('computers')"
          >
        </div><Button
          size="small"
          @click="add"
        >
          <Plus />{{ t('newComputer') }}
        </Button>
      </div>
      <div
        v-if="permanentComputers.length"
        class="resource-list"
      >
        <button
          v-for="c in visibleComputers"
          :key="c.id"
          class="resource-row"
          @click="edit(c)"
        >
          <span class="resource-symbol"><Monitor v-if="c.kind !== 'container'" /><Server v-else /></span><span><strong>{{ c.name }}</strong><small>{{ computerSummary(c, t) }}</small></span><span
            class="badge"
            :class="{ good: c.online, bad: c.revoked }"
          >{{ t(c.revoked ? 'revoked' : c.online ? 'online' : 'offline') }}</span><ChevronRight />
        </button><p
          v-if="!visibleComputers.length"
          class="empty"
        >
          {{ t('computersNoMatch') }}
        </p>
      </div>
      <div
        v-else-if="!temporaryComputers.length"
        class="empty-state"
      >
        <Monitor /><strong>{{ t('noComputers') }}</strong><p>{{ t('noComputersHint') }}</p><Button
          variant="primary"
          @click="add"
        >
          {{ t('newComputer') }}
        </Button>
      </div>
      <SettingsSection
        v-if="temporaryComputers.length"
        :title="t('temporaryComputer.sectionTitle')"
      >
        <div
          v-for="c in temporaryComputers"
          :key="c.id"
          class="resource-row resource-row-static"
        >
          <span class="resource-symbol"><Terminal /></span>
          <span>
            <strong>{{ c.name }}</strong>
            <small>{{ temporarySummary(c) }}</small>
          </span>
          <span
            class="badge"
            :class="{ good: c.online }"
          >{{ t(c.online ? 'online' : 'offline') }}</span>
          <Button
            size="small"
            variant="danger"
            :busy="disconnectingID === c.id"
            :disabled="Boolean(disconnectingID) || action.busy.value"
            @click="disconnectTemporary(c.id)"
          >
            {{ t('temporaryComputer.disconnectAndRemove') }}
          </Button>
        </div>
      </SettingsSection>
    </template>
    <template v-else>
      <button
        type="button"
        class="provider-back"
        @click="selectedID = ''"
      >
        <ArrowLeft />{{ t('allComputers') }}
      </button>
      <div class="settings-detail-heading">
        <span class="resource-symbol"><Monitor v-if="selected.kind !== 'container'" /><Server v-else /></span>
        <div class="settings-detail-identity">
          <h2>{{ selected.name }}</h2>
        </div><span
          class="badge"
          :class="{ good: selected.online, bad: selected.revoked }"
        >{{ t(selected.revoked ? 'revoked' : selected.online ? 'online' : 'offline') }}</span>
      </div>
      <p
        v-if="selected.last_error"
        class="error-box"
      >
        {{ selected.last_error }}
      </p>
      <SettingsSection :title="t('basicInfo')">
        <SettingsRow :label="t('name')">
          <SettingsText
            :value="selected.name"
            :draft-key="`computer:${selected.id}/name`"
            :label="t('name')"
            required
            @commit="updateSetting(selected!.id, 'name', $event)"
          />
        </SettingsRow>
        <SettingsRow :label="t('computerInfo.type')">
          <span>{{ t(`computerInfo.kind.${computerKind(selected)}`) }}</span>
        </SettingsRow>
        <ComputerAPIAccessRow
          :model-value="!saves.value(`computer:${selected.id}/computer_api_disabled`, selected.computer_api_disabled ?? false)"
          :disabled="selected.revoked"
          @update:model-value="updateSetting(selected!.id, 'computer_api_disabled', !$event)"
        />
        <SettingsFeedback :scope="[`computer:${selected.id}/name`, `computer:${selected.id}/computer_api_disabled`]" />
      </SettingsSection>
      <SettingsSection
        v-if="selected.kind === 'container'"
        :title="t('computerInfo.container')"
      >
        <SettingsRow
          v-for="fact in containerIdentity(selected)"
          :key="fact.key"
          :label="t(fact.key)"
        >
          <CopyValue
            :value="fact.value"
            :label="t(fact.key)"
          />
        </SettingsRow>
      </SettingsSection>
      <SettingsSection :title="t('computerInfo.environment')">
        <SettingsRow :label="t('computerInfo.daemonVersion')">
          <span>{{ selected.daemon_version || t('computerInfo.unknownVersion') }}</span>
        </SettingsRow>
        <SettingsRow
          v-if="selected.online && selected.connection_ip"
          :label="t('computerInfo.connectionIP')"
        >
          <CopyValue
            :value="selected.connection_ip"
            :label="t('computerInfo.connectionIP')"
          />
        </SettingsRow>
        <SettingsRow
          v-for="fact in computerEnvironment(selected)"
          :key="fact.key"
          :label="t(fact.key)"
        >
          <span class="computer-fact-value">{{ fact.value || '—' }}</span>
        </SettingsRow>
      </SettingsSection>
      <SettingsSection :title="t('computerInfo.storage')">
        <SettingsRow
          v-for="fact in computerStorage(selected)"
          :key="fact.key"
          :label="t(fact.key)"
        >
          <CopyValue
            :value="fact.value"
            :label="t(fact.key)"
          />
        </SettingsRow>
      </SettingsSection>
      <ComputerMaintenance
        v-if="!selected.revoked"
        :computer="selected"
      />
      <SettingsSection
        v-if="settings.includes('agents')"
        :title="t('computerAccess')"
      >
        <template #actions>
          <Button
            size="small"
            :disabled="selected.revoked"
            @click="openAssignment"
          >
            {{ t('chooseBotAccess') }}
          </Button>
        </template>
        <RouterLink
          v-for="a in assigned"
          :key="a.id"
          :to="{ path: nav.settings('agents'), query: { agent: a.id, tab: 'computers' } }"
          class="resource-row"
        >
          <span class="agent-avatar">{{ a.avatar || a.name.slice(0, 1) }}</span><span><strong>{{ a.name }}</strong><small v-if="a.default_computer_id === selected.id">{{ t('defaultComputer') }}</small></span><ChevronRight />
        </RouterLink><p
          v-if="!assigned.length"
          class="empty"
        >
          {{ t('noComputerAssignments') }}
        </p>
      </SettingsSection>
      <SettingsSection v-if="!selected.revoked">
        <SettingsRow
          :label="t('revokeConnection')"
          :description="t('revokeComputerHint')"
        >
          <Button
            variant="danger"
            size="small"
            @click="action.error.value = ''; revoking = true"
          >
            {{ t('revokeConnection') }}
          </Button>
        </SettingsRow>
      </SettingsSection>
      <SettingsSection v-else>
        <SettingsRow
          :label="t('deleteComputer')"
          :description="t('deleteComputerHint')"
        >
          <Button
            variant="danger"
            size="small"
            @click="confirmRemoval"
          >
            {{ t('deleteComputer') }}
          </Button>
        </SettingsRow>
      </SettingsSection>
      <ResourceDelete
        :id="selected.id"
        :open="revoking"
        kind="computers"
        :name="selected.name"
        :action-label="t('revokeConnection')"
        :busy="action.busy.value"
        :error-message="action.error.value"
        @update:open="revoking = $event"
        @confirm="revoke"
      />
      <ResourceDelete
        v-if="removalTarget"
        :id="removalTarget.id"
        :open="removing"
        kind="computers"
        :name="removalTarget.name"
        :action-label="t('deleteComputer')"
        :description="t('deleteComputerConfirmHint')"
        :busy="action.busy.value"
        :error-message="action.error.value"
        @update:open="value => { if (!action.busy.value) removing = value }"
        @confirm="remove"
      />
    </template>
    <AddComputerDialog
      v-model:open="adding"
      @connected="openAssignment"
    />
    <Modal
      v-model:open="assign"
      :title="t('chooseBotAccess')"
    >
      <div
        v-if="app.agents.length"
        class="resource-list"
      >
        <RouterLink
          v-for="bot in app.agents"
          :key="bot.id"
          :to="{ path: nav.settings('agents'), query: { agent: bot.id, tab: 'computers' } }"
          class="resource-row"
          @click="assign = false"
        >
          <span class="agent-avatar">{{ bot.avatar || bot.name.slice(0, 1) }}</span><span><strong>{{ bot.name }}</strong></span><ChevronRight />
        </RouterLink>
      </div>
      <RouterLink
        v-else
        :to="nav.settings('agents')"
        class="button button-primary"
        @click="assign = false"
      >
        {{ t('newAgent') }}
      </RouterLink>
    </Modal>
  </div>
</template>
