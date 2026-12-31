<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Lock } from '@astral/icons'
import { useAstralNavigation } from '../navigation'
import type { Session } from '../lib/types'
import { platformGroup, type SessionGroup, type SessionAutomations as Automations, type SessionPatch } from '../lib/sidebar-groups'
import { platformLabel } from '../lib/im-platforms'
import SidebarChatIcon from './SidebarChatIcon.vue'
import SessionMenu from './SessionMenu.vue'
import SessionAutomations from './SessionAutomations.vue'

const props = defineProps<{
  session: Session
  title: string
  typing?: boolean
  agent: string
  chatTitles: Record<string, string>
  selected: boolean
  section: string
  groups: SessionGroup[]
  busy: boolean
  running: boolean
  automations?: Automations
}>()
const emit = defineEmits<{
  rename: []
  navigate: []
  createGroup: []
  move: [group?: SessionGroup]
  presentation: [patch: SessionPatch]
}>()
const nav = useAstralNavigation()
const { t, locale } = useI18n()
const open = ref(false)
const chatCount = computed(() => props.session.chat_bindings?.length ?? 0)
const linkedChats = computed(() => {
  const chats = props.session.chat_bindings
  if (!chats || chats.length < 2) return []
  const lines = chats.slice(0, 6).map(chat => {
    const platform = platformLabel(platformGroup(chat.platform) || chat.platform, locale.value)
    const name = props.chatTitles[chat.conversation_id]?.replace(/\s+/g, ' ').trim()
    return name ? platform + ' · ' + name : platform
  })
  if (chats.length > lines.length) lines.push('+' + (chats.length - lines.length))
  return lines
})
const description = computed(() => {
  if (chatCount.value > 1) return linkedChats.value.join('\n')
  const id = props.session.conversation_id || props.session.chat_bindings?.[0]?.conversation_id
  if (!id) return
  const name = props.chatTitles[id]
  return name !== props.session.title ? name : undefined
})
const label = computed(() => props.session.title + ' · ' + props.agent)
// Use the browser's top layer and anchor positioning to follow a scrolling
// row. Only linked chats in supported browsers need the local handlers.
function preview(event: FocusEvent | PointerEvent) {
  const link = event.currentTarget as HTMLElement
  const hint = link.querySelector<HTMLElement>('.sidebar-chat-preview')
  if (!hint) return
  if (event.type === 'pointerleave' && link.matches(':focus-visible')) return
  const keyboard = event.type === 'focus' && link.matches(':focus-visible')
  const hover = event.type === 'pointerenter' && event instanceof PointerEvent && event.pointerType !== 'touch' && !event.buttons
  if ((keyboard || hover) && !link.closest('.sidebar-dragging')) hint.showPopover()
  else hint.hidePopover()
}
const previewListeners = computed(() =>
  chatCount.value > 1 && typeof CSS !== 'undefined' && CSS.supports('position-area: right') && 'showPopover' in HTMLElement.prototype
    ? { onFocus: preview, onBlur: preview, onPointerenter: preview, onPointerleave: preview, onPointerdown: preview }
    : undefined,
)
</script>
<template>
  <div
    class="session-row"
    :class="{ selected, 'has-automations': automations, 'sidebar-root-session': !session.binding_id && !section.startsWith('group:') }"
    :style="automations ? { '--session-automation-width': automations.timed.length && automations.events.length ? '44px' : '24px' } : undefined"
    @contextmenu.prevent.stop="open = true"
    @keydown.shift.f10.prevent="open = true"
  >
    <RouterLink
      :to="nav.session(session.id)"
      class="session-link"
      :class="{ selected }"
      :title="previewListeners ? undefined : description ? label + '\n' + description : label"
      :aria-description="chatCount > 1 ? description : undefined"
      :aria-current="selected ? 'page' : undefined"
      v-bind="previewListeners"
      draggable="false"
      @click="emit('navigate')"
    >
      <span
        class="sidebar-touch-drag"
        aria-hidden="true"
      />
      <SidebarChatIcon
        v-if="session.binding_id"
        :session="session"
      />
      <span class="session-title-accessible">{{ session.title }}</span>
      <span
        class="session-label"
        :class="{ 'is-typing': typing }"
        aria-hidden="true"
      >{{ title }}</span>
      <span
        v-if="chatCount > 1"
        class="sidebar-linked-count"
        role="img"
        :aria-label="t('sidebarLinks', { count: chatCount })"
      >{{ chatCount }}</span>
      <span
        v-if="previewListeners"
        class="popover sidebar-chat-preview"
        popover="auto"
        aria-hidden="true"
      >
        <strong>{{ label }}</strong>
        <span
          v-for="(line, index) in linkedChats"
          :key="index"
        >{{ line }}</span>
      </span>
      <Lock
        v-if="session.private"
        :aria-label="t('privateSession')"
      >
        <title>{{ t('privateSession') }}</title>
      </Lock>
      <span
        v-if="running"
        class="running-dot"
        role="img"
        :aria-label="t('running')"
      />
    </RouterLink>
    <SessionAutomations
      v-if="automations"
      :items="automations"
    />
    <SessionMenu
      v-model:open="open"
      :session="session"
      :groups="groups"
      :section="section"
      :busy="busy"
      :running="running"
      :automations="automations"
      @rename="emit('rename')"
      @navigate="emit('navigate')"
      @create-group="emit('createGroup')"
      @move="emit('move', $event)"
      @presentation="emit('presentation', $event)"
    />
  </div>
</template>

<style scoped>
.session-link:has(> .sidebar-chat-preview:popover-open) { anchor-name: --sidebar-chat; }
.sidebar-chat-preview:popover-open {
  position: fixed;
  inset: auto;
  margin: 0 10px;
  position-anchor: --sidebar-chat;
  position-area: right;
  align-self: anchor-center;
  position-visibility: anchor-visible;
  max-width: min(320px, 90vw);
  max-height: min(190px, 60dvh);
  padding: 8px 12px;
  overflow: hidden;
  pointer-events: none;
  font-size: 12px;
  font-weight: 400;
  line-height: 20px;
  transition: opacity var(--motion-fast) ease 260ms;
}
.sidebar-chat-preview > * { display: block; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.sidebar-chat-preview > strong { color: var(--ink); font-weight: 550; margin-bottom: 4px; }
.sidebar-chat-preview > span { color: var(--muted); }
.session-link:focus-visible > .sidebar-chat-preview { transition-delay: 0ms; }
.sidebar-dragging .sidebar-chat-preview { visibility: hidden; }
@starting-style {
  .sidebar-chat-preview:popover-open { opacity: 0; }
}
@media (max-width: 600px) {
  .sidebar-chat-preview:popover-open { position-area: bottom; position-try-fallbacks: flip-block; margin: 4px 0; }
}
</style>
