<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight } from '@astral/icons'
import { Collapse } from '@astral/ui'
import type { ProcessItem, SessionState } from '../lib/session-state'
import { runningCall, toolActivity } from '../lib/tool-activity'
import { useAppStore } from '../stores/app'
import Markdown from './Markdown.vue'
import ProcessStep from './ProcessStep.vue'
import RunProgress from './RunProgress.vue'
import ToolCall from './ToolCall.vue'

const props = defineProps<{ items: ProcessItem[]; sessionID: string; state: SessionState; active?: boolean; status?: string; locate?: string }>()
const emit = defineEmits<{ expand: [] }>()
const { t } = useI18n()
const app = useAppStore()
const locate = props.locate && props.items.some(item => item.key === props.locate) ? props.locate : undefined
const open = ref(!!locate)
// The same step can move from a direct tool row into a group when the
// next model request starts. Keep the user's open details across that move.
const expandedTool = ref<string | undefined>(locate)
function onStepToggle(item: ProcessItem, direct = false) {
  if (item.kind === 'tool' && props.items.length === 1) {
    expandedTool.value = expandedTool.value === item.key ? undefined : item.key
    if (direct) open.value = expandedTool.value !== undefined
  }
  emit('expand')
}

const toolItems = computed(() => props.items.filter((item): item is Extract<ProcessItem, { kind: 'tool' }> => item.kind === 'tool'))
function isSyncRunning(item: Extract<ProcessItem, { kind: 'tool' }>) {
  const live = props.state.tools[item.entry.tool!.invocation.execution_id]
  return Boolean(live?.started && !live.ended)
}
function isBackgroundRunning(item: Extract<ProcessItem, { kind: 'tool' }>) {
  return Boolean(props.state.processes?.[item.entry.tool!.invocation.execution_id]?.running)
}
const runningTools = computed(() => toolItems.value.filter(isSyncRunning))
const backgroundTools = computed(() => toolItems.value.filter(item => isBackgroundRunning(item) && !isSyncRunning(item)))
const busy = computed(() => Boolean(props.active || runningTools.value.length || backgroundTools.value.length))
const singleReasoning = computed(() => props.items.length === 1 && props.items[0]?.kind === 'reasoning' ? props.items[0] : undefined)
const directSingleTool = computed(() => {
  if (props.status || (props.active && props.state.view?.approvals?.length) || props.items.length !== 1 || props.items[0]?.kind !== 'tool') return undefined
  const only = props.items[0]
  if (props.active && !isSyncRunning(only) && (!isBackgroundRunning(only) || props.state.view?.attempt?.state === 'running')) return undefined
  return only
})

const targets = {
  computer: (id: string) => app.computers.find(item => item.id === id)?.name,
  agent: (id: string) => Object.values(props.state.subagentActivity ?? {}).findLast(item => item.child_session_id === id)?.name,
}

// Hints are separate from the transcript. In particular, argument text deltas
// and the progress timer never invalidate this list.
const pendingCalls = computed(() => {
  const attempt = props.state.view?.attempt
  if (!props.active || attempt?.state !== 'running' || attempt.purpose !== 'generation') return []
  const preview = props.state.previews[attempt.attempt_id]
  if (!preview || preview.interrupted) return []
  return Object.values(preview.parts)
    .filter(part => part.type === 'tool_call_delta')
    .map(part => part.tool ?? { name: '' })
})

const display = computed(() => {
  if (props.status) return { key: props.status, label: props.status, target: '' }
  if (props.active) {
    const { view, activityStatus, previews, completedAttempts } = props.state
    if (view?.approvals?.length) return { key: 'approval', label: t('approval'), target: '' }
    const attempt = view?.attempt
    const generating = attempt?.state === 'running' && !completedAttempts.has(attempt.attempt_id)
    const preview = generating ? previews[attempt.attempt_id] : undefined
    if (generating && !preview && !runningTools.value.length) {
      return { key: 'waitingModel', label: t('waitingModel'), target: '' }
    }
    if (activityStatus?.source === 'native_reasoning' && activityStatus.text && !runningTools.value.length) {
      return { key: activityStatus.text, label: activityStatus.text, target: '' }
    }
    if (pendingCalls.value.length) return toolActivity(pendingCalls.value, true, t, targets)
    const latest = props.items.at(-1)
    if (latest?.kind === 'tool' && latest.entry.tool?.invocation.call.name === 'handoff' && !latest.entry.tool.result?.is_error) {
      return { key: 'handoff', label: t('toolActivity.handoff'), target: '' }
    }
    if (!runningTools.value.length) {
      if (!preview?.interrupted && ((activityStatus?.source === 'rule' && activityStatus.text === 'thinking')
        || (latest?.kind === 'reasoning' && latest.streaming && latest.text.trimStart()))) {
        return { key: 'thinking', label: t('activityRule.thinking'), target: '' }
      }
      if (preview && !preview.interrupted) return { key: 'modelResponding', label: t('modelResponding'), target: '' }
      return { key: 'working', label: t('working'), target: '' }
    }
  }
  if (runningTools.value.length) return toolActivity(runningTools.value.map(item => runningCall(item.entry)), false, t, targets)
  if (!props.items.length) return { key: 'waiting', label: t('working'), target: '' }
  const names = toolItems.value.map(item => item.entry.tool!.invocation.call.name)
  const summary = names.length
    ? t(names.every(name => name === 'exec_command') ? 'commandsSummary' : names.every(name => name === 'read_file' || name === 'read') ? 'filesReadSummary' : 'executionSummary', { count: names.length })
    : t('thinkingProcess')
  if (backgroundTools.value.length) {
    return {
      key: `bg:${backgroundTools.value.length}:${names.length}`,
      label: t('executionWithBackground', { summary, count: backgroundTools.value.length }),
      target: '',
    }
  }
  return { key: 'summary', label: summary, target: '' }
})

function toggle() {
  emit('expand')
  open.value = !open.value
  expandedTool.value = undefined
}
</script>
<template>
  <div class="activity">
    <ToolCall
      v-if="directSingleTool"
      :entry="directSingleTool.entry"
      :data-scroll-anchor="directSingleTool.key"
      :activity="active && isSyncRunning(directSingleTool) ? display : undefined"
      :session-i-d="sessionID"
      :live="state.tools[directSingleTool.entry.tool!.invocation.execution_id]"
      :process="state.processes?.[directSingleTool.entry.tool!.invocation.execution_id]"
      :initially-open="expandedTool === directSingleTool.key"
      @expand="onStepToggle(directSingleTool, true)"
    >
      <template #progress>
        <RunProgress
          v-if="active && state.view?.run_progress"
          :state="state"
        />
      </template>
    </ToolCall>
    <template v-else>
      <button
        type="button"
        class="activity-line"
        :aria-expanded="items.length ? open : undefined"
        :aria-label="display.target ? display.label + ' ' + display.target : display.label"
        :disabled="!items.length"
        @click="toggle"
      >
        <span
          v-if="busy"
          class="spinner"
          role="status"
          :aria-label="t('working')"
        />
        <span class="activity-label-viewport">
          <Transition name="activity-roll">
            <span
              :key="display.key"
              class="activity-label"
            ><span class="activity-action">{{ display.label }}</span><span
              v-if="display.target"
              class="tool-target"
              :title="display.target"
            >{{ display.target }}</span></span>
          </Transition>
        </span>
        <RunProgress
          v-if="active && state.view?.run_progress"
          :state="state"
        />
        <ChevronRight
          v-if="items.length"
          class="disclosure-chevron"
          :class="{ expanded: open }"
        />
      </button>
      <Collapse :open="open && Boolean(items.length)">
        <div class="disclosure-body">
          <button
            type="button"
            class="disclosure-rail"
            :aria-label="t('collapseDetails')"
            @click="toggle"
          />
          <div class="activity-details">
            <Markdown
              v-if="singleReasoning"
              :data-scroll-anchor="singleReasoning.key"
              :content="singleReasoning.text"
              :streaming="singleReasoning.streaming"
              :session-i-d="sessionID"
            />
            <template v-else>
              <ProcessStep
                v-for="item in items"
                :key="item.key"
                :data-scroll-anchor="item.key"
                :item="item"
                :initially-open="expandedTool === item.key"
                :session-i-d="sessionID"
                :state="state"
                @expand="onStepToggle(item)"
              />
            </template>
          </div>
        </div>
      </Collapse>
    </template>
  </div>
</template>
