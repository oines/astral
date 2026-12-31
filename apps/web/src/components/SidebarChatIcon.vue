<script setup lang="ts">
import { computed } from 'vue'
import { platformGroup, type SidebarSection } from '../lib/sidebar-groups'
import type { Session } from '../lib/types'
import ChatAvatar from './ChatAvatar.vue'

const props = defineProps<{ session?: Session; section?: SidebarSection }>()
type Portrait = { platform: string; binding?: string }
const portraits = computed<Portrait[]>(() => {
  const { session, section } = props
  // Headers identify platforms, never an arbitrary person in a collapsed group.
  if (section?.id.startsWith('platform_')) return [{ platform: section.id.slice('platform_'.length) }]
  if (session && !session.binding_id) return []
  if (session && !session.chat_bindings?.length) {
    const name = session.channel_platform
    return name ? [{ platform: platformGroup(name) || name, binding: session.binding_id }] : []
  }
  // Prefer two distinct platforms. Keep the binding with its own platform
  // so each missing portrait falls back independently, even for two QQ chats.
  const icons: Portrait[] = []
  const rows = session ? [{ session }] : section?.items ?? []
  for (const row of rows) {
    for (const chat of row.session?.chat_bindings ?? []) {
      const platform = platformGroup(chat.platform) || chat.platform
      const icon = { platform, binding: session ? chat.binding_id : undefined }
      if (icons[0] && icons[0].platform !== platform) return [icons[0], icon]
      if (icons.length < 2) icons.push(icon)
    }
  }
  return icons
})
</script>

<template>
  <span
    v-if="portraits.length"
    class="sidebar-chat-icon"
    :aria-hidden="section ? true : undefined"
  >
    <ChatAvatar
      v-for="(icon, index) in portraits"
      :key="icon.binding || index"
      :platform="icon.platform"
      :binding="icon.binding"
    />
  </span>
</template>

<style scoped>
.sidebar-chat-icon {
  --chat-icon-size: 16px;
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: var(--sidebar-icon-column, 18px);
  pointer-events: none;
}
.session-link > .sidebar-chat-icon { margin-inline-start: calc(-1 * var(--sidebar-indent)); }
.sidebar-group-toggle .sidebar-chat-icon { --chat-icon-size: 14px; }

.sidebar-chat-icon > :first-child:not(:only-child) {
  mask-image: radial-gradient(circle calc(var(--chat-icon-size) / 2 + 1px) at 100% 50%, transparent 94%, black);
}
.sidebar-chat-icon > :nth-child(2) { margin-inline-start: calc(var(--chat-icon-size) / -2); }
</style>
