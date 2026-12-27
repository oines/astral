<script setup lang="ts">
import { useAstralConnection } from '../../connection'
import { computed, ref, watch } from 'vue'
import { useQuery } from '@pinia/colada'
import { listBindingsQuery, listConnectionsQuery, listConversationsQuery } from '@astral/sdk/colada'
import { bindConversation, resolveConversation } from '@astral/sdk'
import { Button, Modal, Select } from '@astral/ui'
import { useI18n } from 'vue-i18n'
import { useAction } from '../../composables/useAction'
import { errorText, request } from '../../lib/api'
import { chatIDHint } from '../../lib/im-platforms'
import { useAppStore } from '../../stores/app'
const { sdk } = useAstralConnection()
const props = defineProps<{ open: boolean; agentID: string; connectionID: string; conversationID?: string }>()
const emit = defineEmits<{ 'update:open': [value: boolean]; saved: [] }>()
const { t } = useI18n()
const app = useAppStore()
const action = useAction()
const connections = useQuery(listConnectionsQuery(sdk))
const conversations = useQuery(listConversationsQuery(sdk))
const bindings = useQuery(listBindingsQuery(sdk))
const selectedConversationID = ref('')
const sessionID = ref('')
const externalID = ref('')
const topicID = ref('')
const manual = ref(false)
let opening = 0
const current = computed(() => connections.data.value?.find(c => c.id === props.connectionID && c.agent_id === props.agentID))
const chatIDCommand = computed(() => current.value?.username ? `/chat_id@${current.value.username}` : '/chat_id')
const options = computed(() => conversations.data.value?.filter(c => c.connection_id === props.connectionID && (c.id === props.conversationID || c.id === selectedConversationID.value || !bindings.data.value?.some(b => b.conversation_id === c.id && b.enabled))) ?? [])
const selectedChat = computed(() => options.value.find(c => c.id === selectedConversationID.value))
const sessions = computed(() => app.sessions.filter(s => s.agent_id === props.agentID && !s.binding_id && !s.archived))
const archivedTarget = computed(() => !!sessionID.value && app.sessions.some(session => session.id === sessionID.value && session.archived))
watch(() => [props.open, props.agentID, props.connectionID] as const, ([value]) => {
  opening++; action.busy.value = false; action.error.value = ''
  if (!value) return
  selectedConversationID.value = props.conversationID || ''; sessionID.value = ''; externalID.value = ''; topicID.value = ''; manual.value = false; action.error.value = ''
  void Promise.allSettled([conversations.refetch(), bindings.refetch()])
})
function currentPicker(generation: number, agentID: string, connectionID: string) {
  return props.open && generation === opening && props.agentID === agentID && props.connectionID === connectionID
}
async function pickerAction(generation: number, agentID: string, connectionID: string, work: () => Promise<void>) {
  action.busy.value = true; action.error.value = ''
  try { await work() }
  catch (error) { if (currentPicker(generation, agentID, connectionID)) action.error.value = errorText(error) }
  finally { if (currentPicker(generation, agentID, connectionID)) action.busy.value = false }
}
async function verify() {
  const generation = opening; const agentID = props.agentID; const connectionID = props.connectionID
  await pickerAction(generation, agentID, connectionID, async () => {
    const conversation = await request(resolveConversation({ ...sdk, path: { id: connectionID }, body: { external_id: externalID.value.trim(), topic_id: topicID.value.trim() } }))
    await conversations.refetch()
    if (!currentPicker(generation, agentID, connectionID)) return
    selectedConversationID.value = conversation.id
    manual.value = false
  })
}
async function save() {
  if (archivedTarget.value) { action.error.value = t('bindArchivedTarget'); return }
  if (!selectedChat.value || selectedChat.value.connection_id !== props.connectionID || current.value?.agent_id !== props.agentID) return
  const generation = opening; const agentID = props.agentID; const connectionID = props.connectionID
  const conversationID = selectedChat.value.id; const targetSessionID = sessionID.value
  await pickerAction(generation, agentID, connectionID, async () => {
    await request(bindConversation({ ...sdk, body: { conversation_id: conversationID, session_id: targetSessionID || undefined } }))
    await app.refresh().catch(() => undefined)
    if (!currentPicker(generation, agentID, connectionID)) return
    emit('saved')
    emit('update:open', false)
  })
}

</script>
<template>
  <Modal
    :open="open"
    :title="t(props.conversationID ? 'changeSession' : 'addChat')"
    @update:open="emit('update:open', $event)"
  >
    <p
      v-if="action.error.value"
      class="error-box"
      role="alert"
    >
      {{ action.error.value }}
    </p>
    <template v-if="current">
      <template v-if="!props.conversationID">
        <label
          v-if="options.length"
          class="label"
        >{{ t('chooseChat') }}<Select
          v-model="selectedConversationID"
          :label="t('chooseChat')"
          :placeholder="t('chooseChat')"
          :options="options.map(c => ({ value: c.id, label: c.title, description: c.kind === 'topic' ? t('topicChat', { id: c.topic_id }) : t(c.kind === 'private' ? 'privateChat' : c.kind === 'channel' ? 'channelChat' : 'groupChat') }))"
        /></label>
        <p
          v-else
          class="muted"
        >
          {{ t('discoverChatHint') }}
        </p>
        <p
          v-if="current.adapter === 'telegram.bot'"
          class="muted small"
        >
          {{ t('telegramChatIDHint', { command: chatIDCommand }) }}
        </p>
        <p
          v-if="current.adapter !== 'telegram.bot'"
          class="muted small"
        >
          {{ t(options.length ? 'platformChatIDHint' : 'platformChatIDEmptyHint', { example: chatIDHint(current.adapter) }) }}
        </p>
        <button
          v-if="!manual"
          type="button"
          class="text-button"
          @click="manual = true"
        >
          {{ t('findChatByID') }}
        </button>
        <form
          v-else
          class="stack chat-lookup"
          @submit.prevent="verify"
        >
          <div class="field-grid">
            <label class="label">{{ t('chatID') }}<input
              v-model="externalID"
              :placeholder="chatIDHint(current.adapter)"
              required
            ></label>
            <label
              v-if="current.capabilities.conversation_kinds?.includes('topic')"
              class="label"
            >{{ t('optionalTopicID') }}<input v-model="topicID"></label>
          </div>
          <div class="row">
            <Button
              size="small"
              :busy="action.busy.value"
              :disabled="!externalID.trim()"
              type="submit"
            >
              {{ t('findChatByIDAction') }}
            </Button><Button
              size="small"
              variant="ghost"
              @click="manual = false"
            >
              {{ t('cancel') }}
            </Button>
          </div>
        </form>
      </template>
      <p
        v-else-if="selectedChat"
        class="chat-picker-name"
      >
        {{ selectedChat.title }}
      </p>
      <template v-if="selectedConversationID">
        <p
          v-if="archivedTarget"
          class="text-danger small"
          role="alert"
        >
          {{ t('bindArchivedTarget') }}
        </p>
        <label
          v-if="sessions.length || props.conversationID"
          class="label"
        >{{ t('chatConversation') }}<Select
          v-model="sessionID"
          :label="t('chatConversation')"
          :options="[{ value: '', label: t('createChatSession') }, ...sessions.map(s => ({ value: s.id, label: s.title }))]"
        /></label>
        <p class="muted small">
          {{ t(props.conversationID ? 'replaceSessionHint' : sessionID ? 'bindSessionHint' : 'newChatConversationHint') }}
        </p>
      </template>
      <div class="form-footer">
        <Button
          variant="ghost"
          @click="emit('update:open', false)"
        >
          {{ t('cancel') }}
        </Button><Button
          variant="primary"
          :busy="action.busy.value"
          :disabled="!selectedChat || archivedTarget"
          @click="save"
        >
          {{ t(props.conversationID ? 'changeSession' : 'addChat') }}
        </Button>
      </div>
    </template>
  </Modal>
</template>
