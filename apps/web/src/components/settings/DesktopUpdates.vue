<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { Button, SettingsRow, SettingsSection } from '@astral/ui'
import { useSoftwareUpdates } from '../../composables/useSoftwareUpdates'

const { t } = useI18n()
const { busy, description, progress, actionLabel, failure, act } = useSoftwareUpdates()
</script>
<template>
  <SettingsSection>
    <SettingsRow
      :label="t('desktopUpdateTitle')"
      :description="description"
    >
      <progress
        v-if="progress !== undefined"
        :value="progress"
        max="100"
        :aria-label="t('desktopUpdateProgress')"
      />
      <Button
        v-else
        :busy="busy"
        @click="act()"
      >
        {{ t(actionLabel) }}
      </Button>
    </SettingsRow>
    <p
      v-if="failure"
      class="error-box"
      role="alert"
    >
      {{ failure }}
    </p>
  </SettingsSection>
</template>
<style scoped>
progress { width: var(--settings-control-width); max-width: 100%; accent-color: var(--control-active); }
</style>
