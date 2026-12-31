<script setup lang="ts">
import { provide } from 'vue'
import { useAstralHost } from '../host'
import { createSoftwareUpdates, softwareUpdatesKey } from '../composables/useSoftwareUpdates'

const host = useAstralHost()
if (!host.identity && host.settings.includes('advanced')) provide(softwareUpdatesKey, createSoftwareUpdates())
</script>

<template>
  <slot />
</template>
