<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, ArrowRightLeft, ChevronRight, ExternalLink, Plus, Search, Split, Settings2 } from '@astral/icons'
import { Button, Modal, Select, SettingsRow, SettingsSection, Switch, useDelayedPending } from '@astral/ui'
import { linkSessionChat, resolveConversation, setConversationObservationContext, setConversationProactive, splitSessionChat, switchSessionChats } from '@astral/sdk'
import type { AstralInternalDomainConversation as Chat } from '@astral/sdk'
import { useAppStore } from '../stores/app'
import { useChatLinks, type ChatAction } from '../stores/chat-links'
import { useAstralConnection } from '../connection'
import { useAstralNavigation } from '../navigation'
import { useAstralHost } from '../host'
import { linkedIDs, linkedSessionIndex, sessionCandidates } from '../lib/chat-links'
import { activeSessionTreeIDs } from '../lib/session-tree-activity'
import { errorText, request } from '../lib/api'
import { chatIDHint, platformLabel } from '../lib/im-platforms'
import { formatDateTime } from '../lib/timezone'
import ChannelIcon from './ChannelIcon.vue'
import ChatAvatar from './ChatAvatar.vue'

const props = defineProps<{ action: ChatAction }>()
const app = useAppStore()
const links = useChatLinks()
const { sdk } = useAstralConnection()
const { settings } = useAstralHost()
const { t, locale } = useI18n()
const nav = useAstralNavigation()
const route = useRoute()
const router = useRouter()
const start = props.action
const page = shallowRef<ChatAction>(start)
const kind = computed(() => page.value.kind)
const stack = ref<ChatAction[]>([])
const source = computed(() => app.sessions.find(s => s.id === start.sessionID))
const agent = app.activeAgentID
const accounts = computed(() => links.accounts.filter(a => a.agent_id === agent))
const memberIDs = computed(() => source.value ? linkedIDs(source.value) : [])
const owners = computed(() => linkedSessionIndex(app.sessions, agent))
function bindingID(chatID: string) {
  const session = owners.value.get(chatID)
  return session?.chat_bindings?.find(b => b.conversation_id === chatID)?.binding_id
    ?? (session?.conversation_id === chatID ? session.binding_id : undefined)
}
const chat = computed(() => links.byID.get(page.value.chatID || ''))
const account = computed(() => accounts.value.find(a => a.id === (chat.value?.connection_id || page.value.accountID)))
const target = computed(() => app.sessions.find(s => s.id === page.value.targetID))
const previous = computed(() => app.sessions.find(s => s.id === page.value.previousID))
const limit = ref(50)
const search = ref('')
const chatCode = ref('')
const topic = ref('')
const error = ref('')
const busy = ref(false)
const showSpinner = useDelayedPending(() => links.busy && !links.accounts.length)
const actions = { add: 'choose', link: 'identify', manage: 'manage', settings: 'settings', switch: 'switch', split: 'split', move: 'move', start: 'start', history: 'keepHistory' }
const title = computed(() => t('chatLinks.' + actions[kind.value]))
const needsConfirmation = computed(() => ['start', 'split', 'link'].includes(kind.value) || !!page.value.targetID)
const running = computed(() => {
  const active = activeSessionTreeIDs(app.sessions, app.statuses)
  return [start.sessionID, page.value.targetID, page.value.previousID].some(id => id && active.has(id))
})
const autoStart = start.kind === 'start' && !running.value
const showStarting = useDelayedPending(() => autoStart && busy.value)
const candidates = computed(() => {
  const mode = kind.value
  if (!source.value || (mode !== 'move' && mode !== 'switch' && mode !== 'history')) return []
  return sessionCandidates(app.sessions, source.value, mode).filter(row => matches(row.title))
})
const directory = computed(() => {
  if (kind.value !== 'manage' && kind.value !== 'add') return []
  const own = new Set(memberIDs.value)
  return accounts.value.filter(a => !page.value.accountID || a.id === page.value.accountID).map(a => {
    const rows = links.byAccount.get(a.id) || []
    const items = rows.filter(c => kind.value === 'manage' ? own.has(c.id) : !own.has(c.id) && matches([a.name, a.username, c.title, c.external_id, c.topic_id].join(' ')))
    return { account: a, items }
  }).filter(g => g.items.length || (kind.value === 'add' && !page.value.accountID && !search.value))
})
const destination = computed(() => kind.value === 'move' ? target.value : source.value)
function matches(title: string) {
  return title.toLocaleLowerCase().includes(search.value.trim().toLocaleLowerCase())
}
function current() { return links.action === start && app.activeAgentID === agent }
function close() { if (current()) links.action = undefined }
function go(to: ChatAction['kind'], data: Partial<ChatAction> = {}) {
  if (busy.value) return
  stack.value.push(page.value)
  page.value = { kind: to, sessionID: start.sessionID, ...data }
  search.value = chatCode.value = topic.value = error.value = ''
}
function back() {
  if (busy.value) return
  const parent = stack.value.pop()
  if (!parent) { close(); return }
  page.value = parent
  error.value = search.value = ''
}
function pick(chat: Chat) {
  if (kind.value === 'manage') go('settings', { chatID: chat.id })
  else go('link', { chatID: chat.id, previousID: owners.value.get(chat.id)?.id })
}
function openSession(id: string) {
  close()
  if (window.innerWidth < 760) app.sidebar = false
  void router.push(nav.session(id))
}
function openSettings() {
  const a = account.value
  close()
  void router.push({ path: nav.settings('agents'), query: { agent, platform: a?.platform || 'telegram', account: a?.id, tab: 'channels' } })
}
async function findChat() {
  const a = account.value
  if (!a || busy.value || !chatCode.value.trim()) return
  busy.value = true
  error.value = ''
  try {
    const resolved = await request(resolveConversation({ ...sdk, path: { id: a.id }, body: { external_id: chatCode.value.trim(), topic_id: topic.value.trim() } }))
    if (!current()) return
    links.update(resolved)
    busy.value = false
    if (memberIDs.value.includes(resolved.id)) go('settings', { chatID: resolved.id })
    else pick(resolved)
  } catch (e) { error.value = errorText(e) }
  finally { busy.value = false }
}
async function preference(setting: 'context' | 'reply', enabled: boolean) {
  const c = chat.value
  if (!c || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const options = { ...sdk, path: { id: c.id }, body: { revision: c.revision, enabled } }
    const saved = await request(setting === 'context' ? setConversationObservationContext(options) : setConversationProactive(options))
    if (current()) links.update(saved)
  } catch (e) {
    error.value = errorText(e)
    if (current()) await links.load(true)
  } finally { busy.value = false }
}
async function apply() {
  if (busy.value || !source.value || source.value.agent_id !== agent) return
  const id = source.value.id
  const { chatID, targetID, previousID } = page.value
  busy.value = true
  error.value = ''
  try {
    let selected = id
    if (kind.value === 'start' || kind.value === 'switch') {
      if (kind.value === 'switch' && !target.value) throw new Error(t('chatLinks.stale'))
      const saved = await request(switchSessionChats({ ...sdk, path: { id }, body: { target_id: targetID } }))
      selected = saved.id
    } else if (kind.value === 'split' && chatID) {
      await request(splitSessionChat({ ...sdk, path: { id, chat: chatID } }))
    } else if (chatID && destination.value) {
      const to = destination.value.id
      const from = kind.value === 'move' ? id : previousID
      if (owners.value.get(chatID)?.id !== from) throw new Error(t('chatLinks.stale'))
      await request(linkSessionChat({ ...sdk, path: { id: to }, body: { conversation_id: chatID, previous_session_id: from } }))
      selected = to
    } else throw new Error(t('chatLinks.stale'))
    await app.refreshSessions()
    if (!current()) return
    if (route.params.id === id || route.params.id === previousID || kind.value === 'start' || kind.value === 'switch') openSession(selected)
    else close()
  } catch (e) {
    error.value = errorText(e)
    if (current()) await Promise.allSettled([app.refreshSessions(), links.load(true)])
  } finally { busy.value = false }
}
onMounted(() => {
  void links.load()
  if (autoStart) void apply()
})
</script>

<template>
  <Modal
    :open="!autoStart || showStarting || !!error"
    class="chat-link-dialog"
    :title="title"
    @update:open="v => { if (!v && !busy) close() }"
  >
    <template #leading>
      <Button
        v-if="stack.length"
        variant="ghost"
        size="icon"
        class="link-panel-back"
        :aria-label="t('chatLinks.back')"
        :disabled="busy"
        @click="back"
      >
        <ArrowLeft />
      </Button>
    </template>
    <div
      v-if="error || links.error"
      class="error-box"
      role="alert"
    >
      {{ error || links.error }}
      <Button
        v-if="links.error"
        size="small"
        @click="links.load(true)"
      >
        {{ t('chatLinks.retry') }}
      </Button>
    </div>
    <p
      v-if="!source || source.agent_id !== agent"
      role="alert"
    >
      {{ t('chatLinks.stale') }}
    </p>
    <template v-else-if="needsConfirmation">
      <div
        v-if="chat && account"
        class="link-identity"
      >
        <ChatAvatar
          :platform="account.platform"
          :binding="bindingID(chat.id)"
        />
        <span><strong>{{ chat.title || chat.external_id }}</strong><small>{{ account.name }} · {{ chat.external_id }}{{ chat.topic_id ? ' / ' + chat.topic_id : '' }}</small></span>
      </div>
      <div class="link-implications">
        <p v-if="kind === 'start'">
          {{ t('chatLinks.newHint', { count: memberIDs.length }) }}
        </p>
        <p v-else-if="kind === 'switch'">
          {{ t('chatLinks.switchHint', { count: memberIDs.length, title: target?.title }) }}
        </p>
        <p v-else-if="kind === 'split'">
          {{ t('chatLinks.splitHint', { name: chat?.title, title: source.title }) }}
        </p>
        <template v-else>
          <p v-if="previous || kind === 'move'">
            {{ t('chatLinks.moveFrom', { name: chat?.title, previous: previous?.title || source.title }) }}
          </p>
          <p>{{ t('chatLinks.share', { title: destination?.title }) }}</p>
        </template>
        <p v-if="running">
          {{ t('chatLinks.stopHint') }}
        </p>
      </div>
      <div class="link-actions">
        <Button
          variant="ghost"
          :disabled="busy"
          @click="back"
        >
          {{ t('cancel') }}
        </Button>
        <Button
          variant="primary"
          :busy="busy"
          :disabled="!['start','switch'].includes(kind) && (!chat || !account)"
          @click="apply"
        >
          {{ t(kind === 'start' && running ? 'chatLinks.stopStart' : kind === 'start' ? 'chatLinks.start' : kind === 'split' ? 'chatLinks.split' : kind === 'move' ? 'chatLinks.move' : kind === 'switch' ? 'chatLinks.switch' : 'chatLinks.link') }}
        </Button>
      </div>
    </template>
    <template v-else-if="kind === 'settings' && chat && account">
      <div class="link-identity">
        <ChatAvatar
          :platform="account.platform"
          :binding="bindingID(chat.id)"
        />
        <span><strong>{{ chat.title }}</strong><small>{{ account.name }} · {{ chat.external_id }}</small></span>
      </div>
      <SettingsSection v-if="chat.kind !== 'private'">
        <SettingsRow :label="t('useGroupContext')">
          <Switch
            :label="t('useGroupContext')"
            :model-value="!chat.observation_context_disabled"
            :disabled="busy"
            @update:model-value="v => preference('context', v)"
          />
        </SettingsRow>
        <SettingsRow
          v-if="!chat.observation_context_disabled"
          :label="t('chatLinks.replyMode')"
        >
          <Select
            :label="t('chatLinks.replyMode')"
            :model-value="chat.proactive_enabled ? 'proactive' : 'mentions'"
            :options="[{ value: 'mentions', label: t('replyWhenMentioned') }, { value: 'proactive', label: t('joinDiscussion') }]"
            :disabled="busy"
            @update:model-value="v => preference('reply', v === 'proactive')"
          />
        </SettingsRow>
      </SettingsSection>
      <div class="link-rows link-chat-actions">
        <button @click="go('move', { chatID: chat.id })">
          <ArrowRightLeft />
          <span><strong>{{ t('chatLinks.move') }}</strong><small>{{ t('chatLinks.moveDetail') }}</small></span>
          <ChevronRight />
        </button>
        <button
          v-if="memberIDs.length > 1"
          @click="go('split', { chatID: chat.id })"
        >
          <Split />
          <span><strong>{{ t('chatLinks.split') }}</strong><small>{{ t('chatLinks.splitDetail') }}</small></span>
          <ChevronRight />
        </button>
        <button
          v-if="settings.includes('agents')"
          @click="openSettings"
        >
          <Settings2 /><span>{{ t('chatLinks.openSettings') }}</span><ExternalLink />
        </button>
      </div>
    </template>
    <template v-else-if="kind === 'manage' || kind === 'add'">
      <label
        v-if="kind === 'add'"
        class="search-input"
      >
        <Search /><input
          v-model="search"
          :placeholder="t('chatLinks.search')"
          :aria-label="t('chatLinks.search')"
        >
      </label>
      <span
        v-if="showSpinner"
        class="spinner"
      />
      <template
        v-for="g in directory"
        :key="g.account.id"
      >
        <div class="link-account">
          <ChannelIcon :platform="g.account.platform" />
          <span>{{ g.account.name || platformLabel(g.account.platform, locale) }}</span>
        </div>
        <div class="link-rows">
          <button
            v-for="c in g.items.slice(0, limit)"
            :key="c.id"
            @click="pick(c)"
          >
            <ChatAvatar
              v-if="kind === 'manage'"
              :platform="g.account.platform"
              :binding="bindingID(c.id)"
            />
            <span>
              <strong>{{ c.title || c.external_id }}</strong>
              <small>{{ c.kind === 'private' ? t('chatLinks.privateChat') : c.observation_context_disabled ? t('replyWhenMentioned') : c.proactive_enabled ? t('joinDiscussion') : t('replyWhenMentioned') }} · {{ c.external_id }}{{ c.topic_id ? ' / ' + c.topic_id : '' }}</small>
            </span>
            <ChevronRight />
          </button>
          <button
            v-if="g.items.length > limit"
            @click="limit += 50"
          >
            {{ t('sidebarMore') }}
          </button>
          <button
            v-if="kind === 'add' && !page.accountID"
            @click="go('add', { accountID: g.account.id })"
          >
            {{ t('chatLinks.lookup') }}<Plus />
          </button>
        </div>
      </template>
      <form
        v-if="kind === 'add' && account && page.accountID"
        class="stack"
        @submit.prevent="findChat"
      >
        <label class="label">{{ t('chatLinks.code') }}
          <input
            v-model="chatCode"
            :placeholder="chatIDHint(account.adapter)"
            required
          >
        </label>
        <label
          v-if="account.capabilities.conversation_kinds?.includes('topic')"
          class="label"
        >
          {{ t('chatLinks.topic') }}<input v-model="topic">
        </label>
        <div class="link-actions">
          <Button
            type="submit"
            :busy="busy"
            :disabled="!chatCode.trim()"
          >
            {{ t('chatLinks.verify') }}
          </Button>
        </div>
      </form>
      <p
        v-else-if="!links.busy && accounts.length && !directory.length"
        class="muted"
      >
        {{ t('chatLinks.noMatch') }}
      </p>
      <Button
        v-if="kind === 'manage'"
        @click="go('add')"
      >
        <Plus />{{ t('chatLinks.add') }}
      </Button>
      <Button
        v-if="!links.busy && !accounts.length && settings.includes('agents')"
        @click="openSettings"
      >
        {{ t('chatLinks.connect') }}
      </Button>
    </template>
    <template v-else>
      <label class="search-input">
        <Search /><input
          v-model="search"
          :placeholder="t('chatLinks.sessionSearch')"
          :aria-label="t('chatLinks.sessionSearch')"
        >
      </label>
      <div class="link-rows">
        <button
          v-for="candidate in candidates.slice(0, limit)"
          :key="candidate.id"
          @click="kind === 'history' ? openSession(candidate.id) : go(kind, { chatID: page.chatID, targetID: candidate.id })"
        >
          <span>
            <strong>{{ candidate.title }}</strong>
            <small>{{ formatDateTime(candidate.updated_at, locale, app.displayTimezone) }}{{ candidate.group_id ? ' · ' + app.sessionGroups.find(g => g.id === candidate.group_id)?.name : '' }}</small>
          </span>
          <ChevronRight />
        </button>
        <button
          v-if="candidates.length > limit"
          @click="limit += 50"
        >
          {{ t('sidebarMore') }}
        </button>
      </div>
      <p
        v-if="!candidates.length"
        class="muted"
      >
        {{ t(kind === 'history' ? 'chatLinks.noPast' : 'chatLinks.none') }}
      </p>
    </template>
  </Modal>
</template>

<style>
.chat-link-dialog.modal-content {
  width: min(444px, calc(100vw - 32px));
  padding: 18px 22px 22px;
  gap: 16px;
  --settings-row-min-height: 50px;
  --settings-row-padding: 9px;
  --settings-control-width: 174px;
}
.chat-link-dialog > .row.between { gap: 8px; margin-right: -7px; }
.chat-link-dialog .modal-title { flex: 1; font-size: 17px; line-height: 24px; }
.link-panel-back { margin-left: -8px; color: var(--muted); }
.chat-link-dialog .search-input { margin: 0; background: var(--surface); }
.link-account { display: flex; align-items: center; gap: 8px; font-size: 12px; color: var(--muted); font-weight: 550; }
.link-account > span { overflow-wrap: anywhere; }
.link-account + .link-rows { margin-top: -10px; }
.link-account > .platform-icon { width: 15px; height: 15px; }
.link-identity { display: flex; align-items: center; gap: 12px; }
.link-identity { --chat-icon-size: 24px; }
.link-rows .chat-avatar + span { flex: 1; }
.link-rows { display: flex; flex-direction: column; min-width: 0; }
.link-rows > button {
  display: flex; position: relative; align-items: center; justify-content: space-between; gap: 12px;
  min-height: 42px; padding: 9px 10px; margin-inline: -10px; border-radius: var(--radius-control);
  text-align: left; cursor: pointer; transition: background-color var(--motion-fast) var(--ease-out);
}
.link-rows > button + button::before {
  content: ""; position: absolute; inset: 0 10px auto; height: var(--hairline);
  background: var(--line); pointer-events: none;
}
.link-chat-actions > button + button::before { left: 39px; }
.link-chat-actions > button span { flex: 1; }
.link-rows > button:is(:hover,:focus-visible) { background: var(--hover); }
.link-identity span, .link-rows span { display: grid; min-width: 0; gap: 2px; }
.link-identity strong, .link-rows strong { font-size: 14px; line-height: 20px; font-weight: 500; overflow-wrap: anywhere; }
.link-identity small, .link-rows small { font-size: 12px; line-height: 17px; color: var(--muted); overflow-wrap: anywhere; }
.link-implications { display: grid; gap: 6px; overflow-wrap: anywhere; line-height: 1.65; color: var(--muted); font-size: 13px; }
.chat-link-dialog .link-actions { display: flex; justify-content: flex-end; gap: 8px; }
.chat-link-dialog .link-rows svg { width: 16px; height: 16px; flex: none; color: var(--muted); stroke-width: 1.7; }
.chat-link-dialog .link-rows svg:last-child { width: 14px; height: 14px; }
.chat-link-dialog .preference-row .preference-control { max-width: 58%; }
@media (max-width: 600px) {
  .chat-link-dialog.modal-content { padding: 16px 18px 18px; }
  .chat-link-dialog .preference-row .preference-control { max-width: 100%; }
}
@media (prefers-reduced-motion: reduce) { .link-rows > button { transition: none; } }
</style>
