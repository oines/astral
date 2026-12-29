<script setup lang="ts">
import { useAstralHost } from '../host'
import { useAstralConnection } from '../connection'
import { computed, inject, nextTick, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, useDelayedPending } from '@astral/ui'
import { ArrowDown, Clock3, File, GitBranch, Zap } from '@astral/icons'
import type { Content, Entry, FileRef } from '../lib/types'
import { fileURL, imageURL, object } from '../lib/api'
import { durableTranscriptGroups, externalMessage, liveTranscriptGroups, messageText, scheduledMessage, type SessionState, type TranscriptGroup } from '../lib/session-state'
import { platformLabel } from '../lib/im-platforms'
import { useSurfaceStore } from '../stores/surface'
import Markdown from './Markdown.vue'
import ActivityLine from './ActivityLine.vue'
import TranscriptActions from './TranscriptActions.vue'
import CompactionDivider from './CompactionDivider.vue'
import UserMessageText from './UserMessageText.vue'
import { useTranscriptScroll } from '../composables/useTranscriptScroll'
import { useMessageDay } from '../composables/useSharedNow'
import { createMessageTimeFormatter } from '../lib/message-time'
import { formatDateTime } from '../lib/timezone'
import { useAppStore } from '../stores/app'
import type { TranscriptPosition } from '../lib/transcript-position'
import { messageAttachments } from '../lib/message-attachments'
import { entryWorkIDs, workEntry } from '../lib/work-refs'
import type { WorkOrigin } from '../lib/work-graph'
import { quoteTarget } from '../lib/file-quote'
import { useImagePreviewStore } from '../stores/image-preview'
import SubagentBubble from './SubagentBubble.vue'
const connectionConfig = useAstralConnection()

const props = defineProps<{ state: SessionState; sessionID: string; loadOlder: () => Promise<boolean>; loadingHistory?: boolean; readonly?: boolean; historyWindow?: boolean }>()
const emit = defineEmits<{ fork: [entryID: string]; position: [state: SessionState, position: TranscriptPosition] }>()
const { t, locale } = useI18n()
const surface = useSurfaceStore()
const imagePreview = useImagePreviewStore()
const target = inject(quoteTarget, undefined)
const { features } = useAstralHost()
const app = useAppStore()
const scroller = ref<HTMLElement>()
const content = ref<HTMLElement>()
const needsHistory = computed(() => !!props.state.historyCursor && props.state.historyStartTime === undefined)
const waitingHistory = useDelayedPending(needsHistory)
const scroll = useTranscriptScroll({ scroller, content, sessionID: computed(() => props.sessionID), hasMore: computed(() => !!props.state.historyCursor || !!props.state.subagentActivityNextCursor), needsHistory, loadOlder: () => props.loadOlder(), getPosition: () => props.state.scrollPosition, savePosition: position => emit('position', props.state, position) })

const durable = computed(() => {
  // Live deltas touch previews/tools, not this revision or the durable entries.
  void props.state.historyRevision
  return durableTranscriptGroups(props.state)
})
const groups = computed(() => liveTranscriptGroups(props.state, durable.value))
// A work call can be inside a collapsed group of parallel calls. Only
// recreate the targeted disclosure, never the surrounding live conversation.
const disclosure = shallowRef<{ group: string; block: string; execution: string; key: number }>()
let navigation = 0
async function reveal(origin: WorkOrigin) {
  const key = ++navigation
  if (origin.session_id !== props.sessionID) return false
  const entry = workEntry(props.state.entries, origin) ?? workEntry(props.state.trace, origin)
  if (!entry) return false
  let anchor = entry.id
  if (entry.tool) {
    anchor = entry.tool.invocation.execution_id
    for (const group of groups.value) {
      const block = group.blocks.find(b => b.kind === 'process' && b.items.some(item => item.key === anchor))
      if (!block) continue
      disclosure.value = { group: group.key, block: block.key, execution: anchor, key }
      break
    }
  } else if (entry.message?.role === 'assistant') {
    const content = entry.message.content || []
    const index = origin.part !== undefined && content[origin.part]?.type === 'text' ? origin.part : content.findIndex(part => part.type === 'text')
    anchor = (entry.generation?.attempt_id || entry.id) + ':' + index
  }
  await nextTick()
  if (key !== navigation) return false
  const row = scroller.value?.querySelector<HTMLElement>(`[data-scroll-anchor="${CSS.escape(anchor)}"]`)
  if (!row) return false
  scroller.value?.querySelector('.work-highlight')?.classList.remove('work-highlight')
  if (!scroll.reveal(row)) return false
  row.classList.add('work-highlight')
  return true
}
defineExpose({ reveal })
function groupWork(group: TranscriptGroup) {
  const ids = group.entries.flatMap(entryWorkIDs)
  for (const block of group.blocks) {
    if (block.kind === 'process') for (const item of block.items) {
      if (item.kind === 'tool') ids.push(...entryWorkIDs(item.entry))
    }
  }
  return [...new Set(ids)]
}
function openWork(group: TranscriptGroup) {
  const bot = props.state.view?.agent_id
  if (!bot || bot !== app.activeAgentID) return
  const entry = group.entries[0]
  if (group.role === 'user' && entry) {
    surface.graph(bot, groupWork(group), { session_id: props.sessionID, entry_id: entry.id })
  } else surface.graph(bot, groupWork(group))
}
function openBlock(block: TranscriptGroup['blocks'][number]) {
  const bot = props.state.view?.agent_id
  if (!bot || bot !== app.activeAgentID) return
  if (block.kind === 'subagent-status') {
    surface.graph(bot, [], { child_session_id: block.activity.child_session_id })
    return
  }
  const ids = blockWork(block)
  if (block.kind === 'process' && ids.length === 1) {
    const execution = block.items.find(item => item.kind === 'tool' && entryWorkIDs(item.entry).length)
    if (execution?.kind === 'tool') {
      surface.graph(bot, ids, { session_id: props.sessionID, execution_id: execution.key })
      return
    }
  }
  surface.graph(bot, ids)
}
function blockWork(block: TranscriptGroup['blocks'][number]) {
  if (block.kind !== 'process') return []
  return [...new Set(block.items.flatMap(item => item.kind === 'tool' ? entryWorkIDs(item.entry) : []))]
}
const attachmentCache = new WeakMap<Entry, ReturnType<typeof messageAttachments>>()
const formatTimestamp = computed(() => createMessageTimeFormatter(locale.value, app.displayTimezone))
const day = useMessageDay(() => app.displayTimezone)

// Track unseen activity at the tail while the reader is scrolled up.
const unseenNew = ref(false)
const tailSignature = computed(() => {
  const last = groups.value.at(-1)
  if (!last) return ''
  const lastBlock = last.blocks.at(-1)
  const blockLen = lastBlock?.kind === 'text' ? lastBlock.text.length : lastBlock?.kind === 'process' ? lastBlock.items.length : 0
  return `${groups.value.length}:${last.key}:${last.entries.length}:${last.blocks.length}:${blockLen}`
})
const tailStreaming = computed(() => Boolean(groups.value.at(-1)?.active))
const hasNewActivity = computed(() => scroll.showJump.value && (unseenNew.value || tailStreaming.value))

watch(tailSignature, (next, prev) => {
  if (prev && next !== prev && scroll.showJump.value) unseenNew.value = true
})
watch(() => scroll.showJump.value, shown => {
  if (!shown) unseenNew.value = false
})
watch(() => props.sessionID, () => { unseenNew.value = false })

function groupText(group: TranscriptGroup) { return group.entries.map(messageText).filter(text => text.trim()).join('\n\n') }
function groupTime(group: TranscriptGroup) {
  if (group.role === 'assistant') return group.entries.findLast(entry => messageText(entry))?.time
  if (group.role === 'user') {
    const entry = group.entries.at(-1)
    if (!entry || scheduledMessage(entry) || externalMessage(entry)) return undefined
    return entry.time
  }
  return undefined
}
function statusText(group: TranscriptGroup) {
  const params = { ...group.statusParams }
  if (params.time) params.time = formatDateTime(String(params.time), locale.value, app.displayTimezone, { timeStyle: 'medium' })
  return t(group.status ?? '', params)
}
function fork(group: TranscriptGroup) {
  const entry = group.entries.at(-1)
  if (entry) emit('fork', entry.id)
}
function attachments(entry: Entry) {
  let result = attachmentCache.get(entry)
  if (!result) {
    result = messageAttachments(entry)
    attachmentCache.set(entry, result)
  }
  return result
}
function openFile(file: FileRef) {
  if (file.media_type.startsWith('image/')) {
    imagePreview.show([{ src: connectionConfig.resource(fileURL(file.id, props.sessionID)), downloadUrl: connectionConfig.resource(fileURL(file.id, props.sessionID, true)), name: file.display_name,
      quote: target && !props.readonly ? { target, sessionID: props.sessionID, file } : undefined }])
  } else surface.open({ kind: 'file', id: file.id, sessionID: props.sessionID, ref: file })
}
function openImage(entry: Entry, index: number) {
  imagePreview.show(attachments(entry).images.map(image => ({
    src: connectionConfig.resource(imageURL(props.sessionID, entry.id, image.index)),
    originalSrc: features.attachments && image.file ? connectionConfig.resource(fileURL(image.file.id, props.sessionID)) : undefined,
    downloadUrl: features.attachments && image.file ? connectionConfig.resource(fileURL(image.file.id, props.sessionID, true)) : connectionConfig.resource(imageURL(props.sessionID, entry.id, image.index)),
    name: image.file?.display_name || t('imagePreviewTitle'),
    quote: features.attachments && target && !props.readonly && image.file ? { target, sessionID: props.sessionID, file: image.file } : undefined,
  })), index)
}
function senderInfo(entry: Entry) {
  const meta = object(entry.message?.metadata)
  if (meta.source !== 'im') return undefined
  const sender = object(meta.sender)
  const name = [sender.name, sender.username, sender.id].find(value => typeof value === 'string' && value.trim())
  const platform = typeof meta.platform === 'string' && meta.platform.trim() ? platformLabel(meta.platform.trim(), locale.value) : ''
  return [name, platform].filter(Boolean).join(' · ')
}
function imageDimensions(image: Content) {
  const metadata = object(image.metadata)
  const width = Number(metadata.width)
  const height = Number(metadata.height)
  return { width: width > 0 ? width : undefined, height: height > 0 ? height : undefined }
}
function scheduledTime(entry: Entry) { return formatTimestamp.value(scheduledMessage(entry)?.deliveredAt, day.value) }
function externalTime(entry: Entry) { return formatTimestamp.value(externalMessage(entry)?.deliveredAt, day.value) }
</script>
<template>
  <div class="transcript-viewport">
    <div
      ref="scroller"
      class="transcript-scroll"
      role="region"
      :aria-label="t('conversationMessages')"
      tabindex="0"
      @scroll.passive="scroll.onScroll"
      @scrollend="scroll.onScrollEnd"
      @wheel.passive="scroll.onWheel"
      @touchstart.passive="scroll.onTouchStart"
      @touchmove.passive="scroll.onTouchMove"
      @pointerdown="scroll.onPointerdown"
      @focusin="scroll.onFocusin"
      @keydown="scroll.onKeydown"
    >
      <div
        ref="content"
        class="transcript"
      >
        <div
          v-if="waitingHistory && loadingHistory"
          class="activity-line"
          role="status"
        >
          <span
            class="spinner"
            aria-hidden="true"
          />{{ t('loading') }}
        </div>
        <section
          v-for="(group, groupIndex) in groups"
          :key="group.key"
          v-memo="[group, groupIndex === groups.length - 1, locale, app.displayTimezone, day, state, sessionID, readonly, app.data?.work_graph, disclosure?.group === group.key ? disclosure : null]"
          class="transcript-turn"
          :class="`turn-${group.role}`"
        >
          <CompactionDivider
            v-if="group.role === 'compaction' && group.entries[0]"
            :entry="group.entries[0]"
            :session-i-d="sessionID"
            @expand="scroll.pause"
          />
          <template v-else-if="group.role === 'assistant'">
            <div
              v-for="block in group.blocks"
              :key="block.key"
              :data-scroll-anchor="block.key"
              class="transcript-block"
              :class="{ 'transcript-block-status': block.kind === 'subagent-status' }"
            >
              <ActivityLine
                v-if="block.kind === 'process'"
                :key="disclosure?.block === block.key ? disclosure.key : undefined"
                :items="block.items"
                :active="block.active"
                :status="block.active && group.status !== 'working' ? statusText(group) : undefined"
                :session-i-d="sessionID"
                :state="state"
                :locate="disclosure?.block === block.key ? disclosure.execution : undefined"
                @expand="scroll.pause"
              />
              <Markdown
                v-else-if="block.kind === 'text'"
                class="message message-assistant"
                assistant-reply
                :interactive="!readonly"
                :content="block.text"
                :streaming="block.streaming"
                :session-i-d="sessionID"
              />
              <SubagentBubble
                v-else-if="block.kind === 'subagent-status'"
                :activity="block.activity"
                :session-i-d="sessionID"
                @open="scroll.pause"
              />
              <Button
                v-if="app.data?.work_graph && !historyWindow && (block.kind === 'subagent-status' || blockWork(block).length)"
                class="work-locate"
                variant="ghost"
                size="icon"
                :title="t('work.locate')"
                :aria-label="t('work.locate')"
                @click="openBlock(block)"
              >
                <GitBranch />
              </Button>
            </div>
            <p
              v-if="group.status && !group.active"
              class="run-status"
              role="status"
            >
              {{ statusText(group) }}
            </p>
          </template>
          <article
            v-for="entry in group.role === 'compaction' ? [] : group.entries.filter(entry => group.role === 'user' || attachments(entry).images.length || attachments(entry).files.length)"
            :key="entry.id"
            :data-scroll-anchor="entry.id"
            :class="['message', group.role === 'user' ? 'message-user' : 'message-attachments']"
          >
            <div
              v-if="scheduledMessage(entry)"
              class="message-sender scheduled-message-source"
            >
              <Clock3 aria-hidden="true" />
              <span>{{ t('scheduleTask') }}<template v-if="scheduledMessage(entry)?.title"> · {{ scheduledMessage(entry)?.title }}</template></span>
              <time
                v-if="scheduledTime(entry)"
                :datetime="scheduledTime(entry)?.dateTime"
                :title="scheduledTime(entry)?.full"
              >{{ scheduledTime(entry)?.label }}</time>
            </div>
            <div
              v-else-if="externalMessage(entry)"
              class="message-sender scheduled-message-source"
            >
              <Zap aria-hidden="true" />
              <span>{{ t('wakeTask') }}<template v-if="externalMessage(entry)?.title"> · {{ externalMessage(entry)?.title }}</template><template v-if="externalMessage(entry)?.computers.length"> · {{ externalMessage(entry)?.computers.join('、') }}</template></span>
              <time
                v-if="externalTime(entry)"
                :datetime="externalTime(entry)?.dateTime"
                :title="externalTime(entry)?.full"
              >{{ externalTime(entry)?.label }}</time>
            </div>
            <div
              v-else-if="senderInfo(entry)"
              class="message-sender"
            >
              {{ senderInfo(entry) }}
            </div>
            <div
              v-if="attachments(entry).images.length"
              class="message-images"
              :class="{ 'message-images-multiple': attachments(entry).images.length > 1 }"
            >
              <div
                v-for="image in attachments(entry).images"
                :key="image.index"
                class="message-image"
              >
                <button
                  type="button"
                  class="message-image-trigger"
                  :aria-label="t('previewImage', { name: image.file?.display_name || t('imagePreviewTitle') })"
                  @click="openImage(entry, image.index)"
                >
                  <img
                    :src="connectionConfig.resource(imageURL(sessionID, entry.id, image.index))"
                    :alt="image.file?.display_name || t('historicalImage')"
                    :width="imageDimensions(image.content).width"
                    :height="imageDimensions(image.content).height"
                    decoding="async"
                    loading="lazy"
                  >
                </button>
              </div>
            </div>
            <div
              v-if="attachments(entry).files.length"
              class="message-files"
            >
              <button
                v-for="file in attachments(entry).files"
                :key="file.id"
                type="button"
                class="file-chip"
                :disabled="!features.attachments"
                :title="file.source_boot_id ? file.path : file.display_name"
                @click="openFile(file)"
              >
                <File /><span>{{ file.display_name }}</span>
                <small
                  v-if="file.source_boot_id"
                  class="attachment-original"
                >{{ t('originalFile') }}</small>
              </button>
            </div>
            <UserMessageText
              v-if="group.role === 'user' && messageText(entry).trim()"
              :text="messageText(entry)"
              @expand="scroll.pause"
            />
          </article>
          <TranscriptActions
            v-if="group.role !== 'compaction' && groupText(group) && !group.active"
            :role="group.role"
            :text="groupText(group)"
            :time="groupTime(group)"
            :persistent="group.role === 'assistant' && groupIndex === groups.length - 1"
            :can-fork="group.role === 'assistant' && !readonly"
            @fork="fork(group)"
          >
            <Button
              v-if="app.data?.work_graph && !historyWindow && groupWork(group).length"
              variant="ghost"
              size="icon"
              :title="t('work.locate')"
              :aria-label="t('work.locate')"
              @click="openWork(group)"
            >
              <GitBranch />
            </Button>
          </TranscriptActions>
        </section>
      </div>
    </div>
    <Transition name="float">
      <Button
        v-if="!historyWindow && scroll.showJump.value"
        class="scroll-bottom"
        size="icon"
        :aria-label="t(hasNewActivity ? 'jumpToLatestNew' : 'bottom')"
        @click="unseenNew = false; scroll.bottom()"
      >
        <ArrowDown />
        <span
          v-if="hasNewActivity"
          class="scroll-bottom-dot"
          aria-hidden="true"
        />
      </Button>
    </Transition>
  </div>
</template>
