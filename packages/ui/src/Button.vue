<script setup lang="ts">
import { cva } from 'class-variance-authority'
import { useDelayedPending } from './useDelayedPending'
const props = withDefaults(defineProps<{
  variant?: 'primary' | 'secondary' | 'ghost' | 'danger' | 'danger-solid'
  size?: 'normal' | 'small' | 'icon'
  busy?: boolean
  disabled?: boolean
  type?: 'button' | 'submit' | 'reset'
}>(), { variant: 'secondary', size: 'normal', busy: false, disabled: false, type: 'button' })
const waiting = useDelayedPending(() => props.busy)
const styles = cva('button', {
  variants: {
    variant: { primary: 'button-primary', secondary: 'button-secondary', ghost: 'button-ghost', danger: 'button-danger', 'danger-solid': 'button-danger-solid' },
    size: { normal: '', small: 'button-small', icon: 'button-icon' },
  },
})
</script>
<template>
  <button
    :class="styles({ variant, size })"
    :aria-busy="busy || undefined"
    :disabled="busy || disabled"
    :type="type"
  >
    <span
      v-if="waiting"
      class="spinner"
      aria-hidden="true"
    />
    <slot v-if="!waiting || size !== 'icon'" />
  </button>
</template>
