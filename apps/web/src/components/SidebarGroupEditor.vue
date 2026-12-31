<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, Modal } from '@astral/ui'
import type { SessionGroup } from '../lib/sidebar-groups'
import type { Session } from '../lib/types'
import { useAppStore } from '../stores/app'
import { errorText } from '../lib/api'

const props = defineProps<{ group?: SessionGroup; session?: Session }>()
const emit = defineEmits<{ close: []; created: [id: string] }>()
const app = useAppStore()
const bot = app.activeAgentID
const { t } = useI18n()
const name = ref(props.group?.name ?? '')
const instructions = ref(props.group?.instructions ?? '')
const visible = ref(true)
const busy = ref(false)
const error = ref('')
async function submit() {
  if (!name.value.trim() || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const { id } = await app.saveSessionGroup({
      agent_id: bot, id: props.group?.id, revision: props.group?.revision,
      name: name.value.trim(), instructions: instructions.value.trim(),
    })
    if (app.activeAgentID === bot && !props.group) emit('created', id)
    visible.value = false
  } catch (reason) { error.value = errorText(reason) }
  finally { busy.value = false }
}
</script>
<template>
  <Modal
    :open="visible"
    class="sidebar-group-editor"
    :title="group ? t('sidebarEditGroup') : session ? t('sidebarChooseGroup', { name: session.title }) : t('sidebarNewGroup')"
    @update:open="!busy && (visible = $event)"
    @close-auto-focus="emit('close')"
  >
    <form @submit.prevent="submit">
      <label class="label">
        {{ t('sidebarGroupName') }}
        <input
          v-model="name"
          required
          :disabled="busy"
        >
      </label>
      <label class="label">
        {{ t('sidebarInstructions') }}
        <textarea
          v-model="instructions"
          rows="5"
          :disabled="busy"
        />
        <span class="small muted">{{ t('sidebarInstructionsHint') }}</span>
      </label>
      <p
        v-if="error"
        role="alert"
        class="small text-danger"
      >
        {{ error }}
      </p>
      <div class="form-footer">
        <Button
          variant="ghost"
          :disabled="busy"
          @click="visible = false"
        >
          {{ t('cancel') }}
        </Button>
        <Button
          type="submit"
          :disabled="!name.trim()"
          :busy="busy"
          variant="primary"
        >
          {{ t(group ? 'sidebarApply' : session ? 'sidebarCreateAndMove' : 'sidebarCreateGroup') }}
        </Button>
      </div>
    </form>
  </Modal>
</template>
<style>
.sidebar-group-editor.modal-content { width: min(440px, calc(100vw - 32px)); }
.sidebar-group-editor form { display: grid; gap: 16px; }
.sidebar-group-editor .modal-title { overflow-wrap: anywhere; }
.sidebar-group-editor textarea { resize: vertical; min-height: 90px; max-height: 40dvh; }
.sidebar-group-editor .form-footer { padding-top: 0; }
</style>
