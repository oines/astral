<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { AstralRoot, BotForm, useAstralHost, useAppStore, type Bot } from '@astral/web'

const app = useAppStore()
const host = useAstralHost()
const router = useRouter()
const busy = ref(false)
const error = ref('')
async function create(input: Bot) {
  busy.value = true
  error.value = ''
  try {
    await host.createBot!(input)
    await app.refresh()
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : 'Could not create Bot.'
  } finally { busy.value = false }
}
</script>
<template>
  <AstralRoot>
    <template #onboarding>
      <h1>Your first Bot</h1>
      <BotForm
        :busy="busy"
        :error="error"
        @submit="create"
        @cancel="router.push('/manage/agents')"
      />
    </template>
  </AstralRoot>
</template>
