<script setup lang="ts">
import { computed, onMounted, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { onClickOutside, refDebounced } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { Button, useDelayedPending } from '@astral/ui'
import { Search, X } from '@astral/icons'
import { useAppStore } from '../../stores/app'
import { useWorkAPI, workAge, type WorkNode } from '../../lib/work-graph'
import { errorText } from '../../lib/api'
const props = defineProps<{ bot: string; nodes: Map<string, WorkNode>; region: (id: string) => string | undefined }>()
const emit = defineEmits<{ locate: [id: string]; close: [] }>()
const { read } = useWorkAPI(props.bot)
const app = useAppStore()
const { locale, t } = useI18n()
const wrap = useTemplateRef('wrap')
const input = useTemplateRef('input')
const query = ref('')
const term = refDebounced(query, 160)
const results = useTemplateRef('results')
const offset = ref(0)
const rowHeight = 56
const selected = ref(0)
const rows = shallowRef<WorkNode[]>([])
const matches = computed(() => rows.value.filter(n => props.nodes.has(n.id)))
const error = ref('')
const loading = ref(false)
const pending = useDelayedPending(loading)
onMounted(() => input.value?.focus())
onClickOutside(wrap, () => emit('close'), { ignore: ['.work-search-toggle'] })
watch(term, async (value, _, onCleanup) => {
  const q = value.trim()
  selected.value = 0
  offset.value = 0
  rows.value = []
  error.value = ''
  loading.value = !!q
  if (!q) return
  const controller = new AbortController()
  const { signal } = controller
  onCleanup(() => controller.abort())
  try {
    let cursor: string | undefined
    const found: WorkNode[] = []
    do {
      const part = await read({ view: 'map', filter: 'active', q, cursor, limit: 100 }, signal)
      if (signal.aborted) return
      found.push(...part.nodes)
      cursor = part.next_cursor
    } while (cursor)
    rows.value = found
  } catch (e) { if (!signal.aborted) error.value = errorText(e) }
  finally { if (!signal.aborted) loading.value = false }
})
const start = computed(() => Math.max(0, Math.floor(offset.value / rowHeight) - 2))
function step(n: number) {
  const length = matches.value.length
  const list = results.value
  if (!length || !list) return
  selected.value = (selected.value + n + length) % length
  const y = selected.value * rowHeight
  if (y < list.scrollTop) list.scrollTop = y
  else if (y + rowHeight > list.scrollTop + list.clientHeight) list.scrollTop = y + rowHeight - list.clientHeight
}
function choose() {
  const item = matches.value[selected.value]
  if (item && query.value === term.value) emit('locate', item.id)
}
defineExpose({ focus: () => input.value?.select() })
</script>
<template>
  <div
    ref="wrap"
    class="work-search popover"
    @keydown.esc.stop.prevent="emit('close')"
  >
    <div class="row">
      <Search />
      <input
        ref="input"
        v-model="query"
        :aria-label="t('work.search')"
        :placeholder="t('work.search')"
        autocomplete="off"
        @keydown.down.prevent="step(1)"
        @keydown.up.prevent="step(-1)"
        @keydown.enter.prevent="!$event.isComposing && choose()"
      >
      <span
        v-if="pending"
        class="spinner"
      />
      <span
        v-else-if="matches.length && query === term"
        class="muted"
      >{{ selected + 1 }} / {{ matches.length }}</span>
      <Button
        size="icon"
        variant="ghost"
        :aria-label="t('cancel')"
        @click="emit('close')"
      >
        <X />
      </Button>
    </div>
    <div
      v-if="query.trim() && query === term && !loading"
      ref="results"
      class="work-results"
      @scroll="offset = results?.scrollTop || 0"
    >
      <p v-if="!matches.length">
        {{ error || t('work.none') }}
      </p>
      <div :style="{ height: start * rowHeight + 'px' }" />
      <button
        v-for="(n, i) in matches.slice(start, start + 12)"
        :key="n.id"
        type="button"
        :class="{ highlighted: selected === i + start }"
        @click="emit('locate', n.id)"
      >
        <strong>{{ n.title }}</strong>
        <span><span>{{ region(n.id) }}</span><time>{{ workAge(n.created_at, locale, app.displayTimezone) }}</time></span>
      </button>
      <div :style="{ height: Math.max(0, matches.length - start - 12) * rowHeight + 'px' }" />
    </div>
  </div>
</template>
<style scoped>
.work-search { position: absolute; z-index: 4; top: 46px; right: 12px; width: min(346px, 100% - 24px); font-size: 13px; padding: 6px; }
.work-search > .row { padding-left: 8px; gap: 8px; }
.work-search > .row > svg { width: 16px; color: var(--muted); }
input { min-width: 0; flex: 1; }
time { flex: none; }
.work-results { margin-top: 4px; padding-top: 4px; border-top: 1px solid var(--line); max-height: min(370px, 54dvh); overflow: auto; }
.work-results p { padding: 10px; color: var(--muted); }
.work-results button { height: 56px; display: grid; gap: 2px; width: 100%; text-align: left; padding: 8px 10px; border-radius: var(--radius-control); }
.work-results strong, .work-results span { min-width: 0; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; font-weight: 500; }
.work-results button > span { display: flex; justify-content: space-between; color: var(--muted); gap: 10px; font-size: 12px; }
.work-results button:hover, .work-results:not(:hover) .highlighted { background: var(--hover); }
</style>
