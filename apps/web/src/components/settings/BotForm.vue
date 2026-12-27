<script setup lang="ts">
import { reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button } from '@astral/ui'
import { newMeta } from '../../lib/api'
import type { Agent } from '../../lib/types'
import ModelSelection from '../ModelSelection.vue'

const props = defineProps<{ busy?: boolean; error?: string }>()
const emit = defineEmits<{ submit: [input: Agent]; cancel: [] }>()
const { t } = useI18n()
const draft = reactive<Agent>({ ...newMeta(), name: '', avatar: '', default_model_id: '', model_auto_restore: false, handoff_enabled: false, intelligent_ui_enabled: false, allowed_computers: [] })
function submit() {
  if (!props.busy) emit('submit', { ...draft, name: draft.name.trim() })
}
</script>
<template>
  <form
    class="stack"
    @submit.prevent="submit"
  >
    <p
      v-if="error"
      class="error-box"
      role="alert"
    >
      {{ error }}
    </p>
    <label class="label">{{ t('name') }}<input
      v-model="draft.name"
      required
      autofocus
    ></label>
    <label class="label">{{ t('avatar') }}<input
      v-model="draft.avatar"
      maxlength="8"
      :placeholder="draft.name.slice(0, 1)"
    ></label>
    <label class="label">{{ t('defaultModel') }}<ModelSelection
      :model-value="draft.default_model_id || ''"
      :reasoning="draft.default_reasoning"
      :label="t('defaultModel')"
      :empty-label="t('chooseInConversation')"
      @select="value => { draft.default_model_id = value.profile_id; draft.default_reasoning = value.reasoning }"
    /></label>
    <div class="form-footer">
      <Button
        variant="ghost"
        @click="emit('cancel')"
      >
        {{ t('cancel') }}
      </Button><Button
        type="submit"
        variant="primary"
        :busy="busy"
      >
        {{ t('newAgent') }}
      </Button>
    </div>
  </form>
</template>
