<script setup lang="ts">
import { useAstralHost } from './host'
import { useAstralNavigation } from './navigation'
import { computed, onBeforeUnmount, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import OnboardingPage from './pages/OnboardingPage.vue'
import ChatPageSkeleton from './components/ChatPageSkeleton.vue'
import ManualCopyDialog from './components/ManualCopyDialog.vue'
import ImagePreviewHost from './components/ImagePreviewHost.vue'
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
const showInitialLoading = useDelayedPending(() => app.authorized && !app.data && !app.query.error)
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
  <template v-else-if="app.data">
    <slot
      v-if="!inSettings && (host.onboarding ? host.onboarding(app.data) : host.features.computers && app.data.onboarding?.completed === false)"
      name="onboarding"
    >
      <OnboardingPage />
    </slot>
    <slot v-else>
      <RouterView v-slot="{ Component }">
        <KeepAlive>
          <component :is="Component" />
        </KeepAlive>
      </RouterView>
    </slot>
  </template>
  <ChatPageSkeleton
    v-else-if="showInitialLoading && !inSettings && !app.query.error"
    :sidebar="app.sidebar"
    :welcome="!route.params.id"
  />
  <div
    v-else-if="app.query.error || showInitialLoading"
    class="login-screen"
  >
    <div class="stack">
      <AstralLogo lockup />
      <p
        v-if="app.query.error"
        class="error-box"
      >
        {{ errorText(app.query.error) }}
      </p>
      <p
        v-else
        class="muted"
      >
        {{ t('connecting') }}
      </p>
      <Button
        v-if="app.query.error"
        @click="app.refresh"
      >
        {{ t('retry') }}
      </Button>
    </div>
  </div>
  <ManualCopyDialog />
  <ImagePreviewHost v-if="app.authorized" />
</template>
