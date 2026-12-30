<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useVirtualList } from '@vueuse/core'
import { ChevronDown, CornerDownRight, X } from '@astral/icons'
import { Button, Popover } from '@astral/ui'
import type { WorkRef } from '../lib/work-refs'

const props = defineProps<{ items: WorkRef[]; busy: boolean }>()
const emit = defineEmits<{ locate: [id: string]; remove: [id: string]; clear: [] }>()
const { t } = useI18n()
const open = ref(false)
const label = computed(() => t('work.referenceCount', props.items.length))
const { list, containerProps, wrapperProps } = useVirtualList(computed(() => props.items), { itemHeight: 36, overscan: 4 })
</script>

<template>
  <!-- Keep the list open if removing an item brings the count below the threshold. -->
  <span
    v-if="items.length > 12 || open"
    class="attachment-chip work-chip"
  >
    <Popover
      v-model:open="open"
      side="top"
      :label="label"
    >
      <template #trigger>
        <button
          type="button"
          class="attachment-preview-file"
        ><CornerDownRight /><span>{{ label }}</span><ChevronDown /></button>
      </template>
      <div
        v-bind="containerProps"
        class="work-ref-list"
        role="list"
        tabindex="0"
        :aria-label="label"
        @keydown.esc.stop.prevent="open = false"
      >
        <div v-bind="wrapperProps">
          <div
            v-for="{ data: work, index } in list"
            :key="work.id"
            class="work-ref-row"
            role="listitem"
            :aria-posinset="index + 1"
            :aria-setsize="items.length"
          >
            <button
              type="button"
              class="menu-item"
              :disabled="!work.title"
              :title="work.title"
              :aria-label="t('work.locate') + ' · ' + work.title"
              @click="open = false; emit('locate', work.id)"
            ><span>{{ work.title || t('work.missing') }}</span></button>
            <Button
              size="icon"
              variant="ghost"
              :aria-label="t('work.removeRef', { title: work.title })"
              :disabled="busy"
              @click="emit('remove', work.id)"
            ><X /></Button>
          </div>
        </div>
      </div>
    </Popover>
    <button
      type="button"
      :disabled="busy"
      :aria-label="t('work.removeAllRefs')"
      :title="t('work.removeAllRefs')"
      @click="emit('clear')"
    ><X /></button>
  </span>
  <template v-else>
    <span
      v-for="work in items"
      :key="work.id"
      class="attachment-chip work-chip"
      :title="work.title"
    >
      <button
        type="button"
        class="attachment-preview-file"
        :disabled="!work.title"
        :aria-label="t('work.locate')"
        @click="emit('locate', work.id)"
      ><CornerDownRight /><span>{{ work.title || t('work.missing') }}</span></button>
      <button
        type="button"
        :disabled="busy"
        :aria-label="t('work.removeRef', { title: work.title })"
        @click="emit('remove', work.id)"
      ><X /></button>
    </span>
  </template>
</template>
<style scoped>
.work-ref-list { width: min(320px, 100vw - 40px); max-height: min(288px, var(--reka-popover-content-available-height, 50vh) - 16px); overscroll-behavior: contain; overflow-anchor: none; }
.work-ref-row { display: flex; align-items: center; height: 36px; }
.work-ref-row .menu-item { flex: 1; min-width: 0; padding-block: 6px; }
.work-ref-row .menu-item span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.work-ref-row .button-icon { color: var(--muted); }
</style>
