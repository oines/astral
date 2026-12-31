import { defineStore } from 'pinia'
import { computed, shallowRef, ref } from 'vue'
import { listConnections, listConversations, type AstralInternalDomainConversation as Chat, type AstralInternalHttpapiConnectionView as Account } from '@astral/sdk'
import { useAstralConnection } from '../connection'
import { request, errorText } from '../lib/api'

export type ChatAction = {
  kind: 'add' | 'manage' | 'switch' | 'history' | 'move' | 'link' | 'split' | 'start' | 'settings'
  sessionID: string
  accountID?: string
  chatID?: string
  targetID?: string
  previousID?: string
}

export const useChatLinks = defineStore('chatLinks', () => {
  const { sdk } = useAstralConnection()
  const action = shallowRef<ChatAction>()
  const accounts = shallowRef<Account[]>([])
  const chats = shallowRef<Chat[]>([])
  const titles = computed(() => Object.fromEntries(chats.value.map(c => [c.id, c.title])))
  const byID = computed(() => new Map(chats.value.map(c => [c.id, c])))
  const byAccount = computed(() => {
    const result = new Map<string, Chat[]>()
    for (const chat of chats.value) {
      const rows = result.get(chat.connection_id)
      if (rows) rows.push(chat)
      else result.set(chat.connection_id, [chat])
    }
    return result
  })
  const busy = ref(false)
  const error = ref('')
  let generation = 0
  let loaded = 0
  let inflight: Promise<void> | undefined
  function reset() {
    generation++
    action.value = undefined
    chats.value = []
    accounts.value = []
    error.value = ''
    busy.value = false
    inflight = undefined
    loaded = 0
  }
  function load(force = false) {
    if (inflight) return inflight
    if (!force && Date.now() - loaded < 15000) return Promise.resolve()
    const current = ++generation
    busy.value = true
    error.value = ''
    inflight = Promise.all([request(listConnections(sdk)), request(listConversations(sdk))]).then(([connections, conversations]) => {
      if (current !== generation) return
      accounts.value = connections
      chats.value = conversations
      loaded = Date.now()
    }).catch(e => {
      if (current === generation) error.value = errorText(e)
    }).finally(() => {
      if (current !== generation) return
      busy.value = false
      inflight = undefined
    })
    return inflight
  }
  function update(chat: Chat) {
    generation++
    busy.value = false
    inflight = undefined
    const index = chats.value.findIndex(c => c.id === chat.id)
    if (index < 0) chats.value = [...chats.value, chat]
    else chats.value = chats.value.map(c => c.id === chat.id ? chat : c)
  }
  return { accounts, chats, titles, byAccount, byID, action, error, busy, reset, load, update }
})
