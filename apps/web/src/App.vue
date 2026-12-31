<script setup lang="ts">
import { useAstralHost } from './host'
import { useAstralNavigation } from './navigation'
import { computed, onBeforeUnmount, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import OnboardingPage from './pages/OnboardingPage.vue'
import ChatPageSkeleton from './components/ChatPageSkeleton.vue'
import ManualCopyDialog from './components/ManualCopyDialog.vue'
import ImagePreviewHost from './components/ImagePreviewHost.vue'
import SoftwareUpdateScope from './components/SoftwareUpdateScope.vue'
import { useI18n } from 'vue-i18n'
import { Button, useDelayedPending } from '@astral/ui'
import { AstralLogo } from '@astral/icons'
import { useAppStore } from './stores/app'
import { errorText } from './lib/api'

import LoginPage from './pages/LoginPage.vue'
import { useAuthStore } from './stores/auth'
import { useImagePreviewStore } from './stores/image-preview'
const nav = useAstralNavigation()
const host = useAstralHost()

const auth = useAuthStore()
const app = useAppStore()
const images = useImagePreviewStore()
void auth.refresh()
const route = useRoute()
const router = useRouter()
const unsubscribeSettings = window.astralDesktop?.onSettings?.(() => { void router.push(nav.settings('general')) })
onBeforeUnmount(() => unsubscribeSettings?.())
const inSettings = computed(() => nav.inSettings(route.path))
const showOnboarding = computed(() => {
  if (!app.data || inSettings.value) return false
  if (host.onboarding) return host.onboarding({ ...app.data, sessions: app.sessions, computers: app.computers })
  return !host.identity && host.features.computers && app.data.onboarding?.completed === false
})
const showInitialLoading = useDelayedPending(() => app.authorized && (!app.data || app.initialPending) && !app.initialError)
watch(() => route.path, path => {
  if (!nav.inSettings(path)) app.lastChatPath = path
}, { immediate: true })
watch(() => route.fullPath, () => images.close())
const { t, locale } = useI18n()
watch(() => app.data?.preferences.language, language => {
  if (language === 'zh' || language === 'en') locale.value = language
}, { immediate: true })
</script>
<template>
  <div
    v-if="!auth.ready"
    class="login-screen"
  >
    <div class="login-form stack">
      <AstralLogo lockup />
      <p class="muted">
        {{ auth.error || t('authLoading') }}
      </p>
      <Button
        v-if="auth.error"
        @click="auth.refresh"
      >
        {{ t('retry') }}
      </Button>
    </div>
  </div>
  <slot
    v-else-if="!app.authorized"
    name="signed-out"
  >
    <LoginPage v-if="!host.identity" />
  </slot>
  <template v-else-if="app.data && !app.initialPending">
    <slot
      v-if="showOnboarding && (!host.identity || $slots.onboarding)"
      name="onboarding"
    >
      <OnboardingPage v-if="!host.identity" />
    </slot>
    <SoftwareUpdateScope v-else>
      <slot>
        <RouterView v-slot="{ Component }">
          <KeepAlive>
            <component :is="Component" />
          </KeepAlive>
        </RouterView>
      </slot>
    </SoftwareUpdateScope>
  </template>
  <ChatPageSkeleton
    v-else-if="showInitialLoading && !inSettings && !app.initialError"
    :sidebar="app.sidebar"
    :welcome="!route.params.id"
  />
  <div
    v-else-if="app.initialError || showInitialLoading"
    class="login-screen"
  >
    <div class="stack">
      <AstralLogo lockup />
      <p
        v-if="app.initialError"
        class="error-box"
      >
        {{ errorText(app.initialError) }}
      </p>
      <p
        v-else
        class="muted"
      >
        {{ t('connecting') }}
      </p>
      <Button
        v-if="app.initialError"
        @click="app.refresh"
      >
        {{ t('retry') }}
      </Button>
    </div>
  </div>
  <ManualCopyDialog />
  <ImagePreviewHost v-if="app.authorized" />
</template>
