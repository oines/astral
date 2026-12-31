<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight, MessageCircle, Plus, Settings2, RefreshCw, History, Check, Search } from '@astral/icons'
import { MenuItem, MenuPortal, MenuSub, MenuSubContent, MenuSubTrigger, MenuSeparator } from '@astral/ui'
import { useAppStore } from '../stores/app'
import { useChatLinks, type ChatAction } from '../stores/chat-links'
import { linkedIDs, linkedSessionIndex, sessionCandidates } from '../lib/chat-links'
import { platformLabel } from '../lib/im-platforms'
import type { Session } from '../lib/types'
import ChannelIcon from './ChannelIcon.vue'

const props = defineProps<{ session: Session }>()
const app = useAppStore()
const links = useChatLinks()
const { t, locale } = useI18n()
const ids = computed(() => linkedIDs(props.session))
const owners = computed(() => linkedSessionIndex(app.sessions, props.session.agent_id))
const platforms = computed(() => [...new Set(accounts.value.map(a => a.platform))])
const accounts = computed(() => links.accounts.filter(a => a.agent_id === props.session.agent_id))
const previous = computed(() => sessionCandidates(app.sessions, props.session, 'history').slice(0, 3))
const compact = window.matchMedia('(max-width: 760px), (pointer: coarse)').matches
function choose(kind: ChatAction['kind'], details: Partial<ChatAction> = {}) {
  links.action = { sessionID: props.session.id, kind, ...details }
}
function date(time: string) {
  return new Intl.DateTimeFormat(locale.value, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', timeZone: app.displayTimezone?.startsWith('__') ? undefined : app.displayTimezone }).format(new Date(time))
}
onMounted(() => { void links.load() })
</script>

<template>
  <MenuItem
    v-if="compact || !platforms.length"
    class="menu-item"
    @select="choose('add')"
  >
    <MessageCircle />{{ t(session.binding_id ? 'chatLinks.add' : 'chatLinks.link') }}
  </MenuItem>
  <MenuSub v-else>
    <MenuSubTrigger class="menu-item sidebar-sub-trigger">
      <MessageCircle /><span>{{ t(session.binding_id ? 'chatLinks.add' : 'chatLinks.link') }}</span><ChevronRight />
    </MenuSubTrigger>
    <MenuPortal>
      <MenuSubContent
        class="popover session-menu sidebar-submenu"
        :collision-padding="8"
        :side-offset="4"
      >
        <MenuItem
          class="menu-item"
          @select="choose('add')"
        >
          <Search />{{ t('chatLinks.search') }}
        </MenuItem>
        <MenuSeparator class="separator" />
        <MenuSub
          v-for="platform in platforms"
          :key="platform"
        >
          <MenuSubTrigger class="menu-item sidebar-sub-trigger">
            <ChannelIcon :platform="platform" /><span>{{ platformLabel(platform, locale) }}</span><ChevronRight />
          </MenuSubTrigger>
          <MenuPortal>
            <MenuSubContent
              class="popover session-menu sidebar-submenu"
              :collision-padding="8"
              :side-offset="4"
            >
              <MenuSub
                v-for="account in accounts.filter(a => a.platform === platform)"
                :key="account.id"
              >
                <MenuSubTrigger class="menu-item sidebar-sub-trigger">
                  <span>{{ account.name || account.username || account.account_id }}</span><ChevronRight />
                </MenuSubTrigger>
                <MenuPortal>
                  <MenuSubContent
                    class="popover session-menu sidebar-submenu chat-submenu"
                    :collision-padding="8"
                    :side-offset="4"
                  >
                    <MenuItem
                      v-for="chat in links.byAccount.get(account.id)?.slice(0, 16)"
                      :key="chat.id"
                      class="menu-item"
                      :disabled="ids.includes(chat.id)"
                      @select="choose('link', { chatID: chat.id, previousID: owners.get(chat.id)?.id })"
                    >
                      <Check v-if="ids.includes(chat.id)" />
                      <span>{{ chat.title || chat.external_id }}</span>
                    </MenuItem>
                    <MenuSeparator
                      v-if="links.byAccount.get(account.id)?.length"
                      class="separator"
                    />
                    <MenuItem
                      class="menu-item"
                      @select="choose('add', { accountID: account.id })"
                    >
                      <Plus />{{ t('chatLinks.lookup') }}
                    </MenuItem>
                  </MenuSubContent>
                </MenuPortal>
              </MenuSub>
            </MenuSubContent>
          </MenuPortal>
        </MenuSub>
      </MenuSubContent>
    </MenuPortal>
  </MenuSub>
  <template v-if="session.binding_id">
    <MenuItem
      class="menu-item"
      @select="choose('manage')"
    >
      <Settings2 />{{ t('chatLinks.manage') }}<span class="chat-count">{{ ids.length }}</span>
    </MenuItem>
    <MenuSub>
      <MenuSubTrigger class="menu-item sidebar-sub-trigger">
        <RefreshCw /><span>{{ t('chatLinks.switch') }}</span><ChevronRight />
      </MenuSubTrigger>
      <MenuPortal>
        <MenuSubContent
          class="popover session-menu sidebar-submenu"
          :collision-padding="8"
          :side-offset="4"
        >
          <MenuItem
            class="menu-item"
            @select="choose('start')"
          >
            <Plus />{{ t('chatLinks.start') }}
          </MenuItem>
          <MenuSeparator class="separator" />
          <MenuItem
            class="menu-item"
            disabled
          >
            <Check />{{ t('chatLinks.current') }}
          </MenuItem>
          <MenuItem
            v-for="past in previous"
            :key="past.id"
            class="menu-item"
            @select="choose('switch', { targetID: past.id })"
          >
            <History />{{ date(past.updated_at) }}
          </MenuItem>
          <MenuItem
            class="menu-item"
            @select="choose('history')"
          >
            <History />{{ t('chatLinks.history') }}
          </MenuItem>
          <MenuItem
            class="menu-item"
            @select="choose('switch')"
          >
            <Search />{{ t('chatLinks.pick') }}
          </MenuItem>
        </MenuSubContent>
      </MenuPortal>
    </MenuSub>
  </template>
</template>

<style>
.chat-count { margin-inline-start: auto; color: var(--muted); font-variant-numeric: tabular-nums; }
.chat-submenu .menu-item > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
