<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AstralCoreReasoningOptions as Reasoning } from '@astral/sdk'
import { ModelPicker } from '@astral/ui'
import { ChevronDown } from '@astral/icons'
import ProviderQuota from './ProviderQuota.vue'
import { useProviderQuotas } from '../composables/useProviderQuotas'
import { useAppStore } from '../stores/app'
import { modelReasoningLevels, reasoningSelection, type ModelSelection } from '../lib/model-reasoning'
import { modelUnavailableLabel } from '../lib/model-availability'

const props = withDefaults(defineProps<{ modelValue: string; reasoning?: Reasoning; label?: string; emptyLabel?: string; offLabel?: string; off?: boolean; allowEmpty?: boolean; allowReselect?: boolean; busy?: boolean; disabled?: boolean; composer?: boolean; unavailableReason?: string; exclude?: string[]; closeOnSelect?: boolean; showProvider?: boolean }>(), { allowEmpty: true, reasoning: undefined, label: undefined, emptyLabel: undefined, offLabel: undefined, unavailableReason: undefined, exclude: undefined })
const emit = defineEmits<{ select: [selection: ModelSelection]; off: [] }>()
const app = useAppStore()
const open = ref(false)
const quotas = useProviderQuotas(open)
const groups = computed(() => quotas.providers.value.map(provider => ({ id: provider.id, label: provider.name, hasDetails: !!quotas.get(provider.id)?.data })))
const { t } = useI18n()
const profile = computed(() => app.models.find(model => model.id === props.modelValue))
const unavailableReason = computed(() => props.modelValue && (props.unavailableReason || !profile.value?.available) ? props.unavailableReason || profile.value?.unavailable_reason || 'model_missing' : '')
const modelName = computed(() => props.off && props.offLabel ? props.offLabel : profile.value?.name || (props.modelValue ? t('model') : props.emptyLabel || t('model')))
const modelLabel = computed(() => unavailableReason.value ? `${modelName.value} · ${modelUnavailableLabel(unavailableReason.value, t)}` : modelName.value)
const reasoningState = computed(() => modelReasoningLevels(unavailableReason.value ? undefined : profile.value, props.reasoning))
const offValue = computed(() => {
  let value = ':off'
  while (value === props.modelValue || app.availableModels.some(model => model.id === value)) value += ':'
  return value
})
const models = computed(() => {
  const result = app.availableModels.filter(model => model.id === props.modelValue || !props.exclude?.includes(model.id)).map(model => ({ value: model.id, label: model.name, group: model.provider_id, groupLabel: model.provider_name || '', keywords: model.model_id, disabled: false, shortcut: false }))
  if (props.offLabel) result.unshift({ value: offValue.value, label: props.offLabel, group: '', groupLabel: '', keywords: '', disabled: false, shortcut: true })
  if (props.emptyLabel && props.allowEmpty !== false) result.unshift({ value: '', label: props.emptyLabel, group: '', groupLabel: '', keywords: '', disabled: false, shortcut: true })
  if (props.modelValue && !result.some(model => model.value === props.modelValue)) result.push({ value: props.modelValue, label: modelLabel.value, group: '', groupLabel: '', keywords: '', disabled: true, shortcut: false })
  return result
})
function chooseModel(profile_id: string) {
  if (props.busy) return
  if (props.offLabel && profile_id === offValue.value) {
    if (!props.off) emit('off')
  } else if (props.off || props.allowReselect || profile_id !== props.modelValue) emit('select', { profile_id, reasoning: undefined })
}
function chooseReasoning(value: string) {
  if (!props.busy && value !== reasoningState.value.value) emit('select', { profile_id: props.modelValue, reasoning: reasoningSelection(value, profile.value) })
}
</script>
<template>
  <ModelPicker
    v-model:open="open"
    :groups="groups"
    :model-value="off ? offValue : modelValue"
    :models="models"
    :reasoning-value="reasoningState.value"
    :reasoning-options="reasoningState.options"
    :labels="{ picker: label, model: t('model'), reasoning: t('reasoning'), provider: t('chooseProvider'), search: t('searchModelOrProvider'), unavailable: t('noSelectableModel'), empty: t('noModelMatch'), previous: t('previousPage'), next: t('nextPage') }"
    :busy="busy"
    :close-on-select="closeOnSelect"
    :side="composer ? 'top' : 'bottom'"
    :align="composer ? 'end' : 'start'"
    @update:model-value="chooseModel"
    @update:reasoning-value="chooseReasoning"
  >
    <template #quota="{ group, groupLabel, part }">
      <ProviderQuota
        v-if="quotas.get(group)?.data"
        :provider-name="groupLabel"
        :state="quotas.get(group)"
        :part="part"
        @refresh="quotas.refresh(group)"
      />
    </template>
    <slot name="trigger">
      <button
        type="button"
        :class="composer ? 'composer-picker model-picker' : 'select-trigger model-selection-trigger'"
        :disabled="disabled"
        :aria-label="[label || t('model'), modelLabel, profile?.provider_name, reasoningState.options.length && reasoningState.label].filter(Boolean).join(' · ')"
      >
        <span>
          {{ modelLabel }}<span
            v-if="!composer && showProvider && profile?.provider_name"
            class="muted"
          > · {{ profile.provider_name }}</span>
        </span><small v-if="!composer && reasoningState.label">· {{ reasoningState.label }}</small><ChevronDown />
      </button>
    </slot>
  </ModelPicker>
</template>
