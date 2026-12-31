<script setup lang="ts">
import { Collapse } from '@astral/ui'
import type { SidebarSection } from '../lib/sidebar-groups'

defineProps<{
  sections: SidebarSection[]
  collapsed: Set<string>
  blocked: Set<string>
}>()
defineSlots<{
  header(props: { section: SidebarSection; first: boolean; last: boolean }): unknown
  default(props: { section: SidebarSection }): unknown
}>()
</script>

<template>
  <section
    v-for="(section, index) in sections"
    :key="section.id"
    :data-sidebar-section="section.id"
    :data-drop-disabled="blocked.has(section.id) || undefined"
  >
    <slot
      name="header"
      :section="section"
      :first="index === 0"
      :last="index === sections.length - 1"
    />
    <Collapse :open="!collapsed.has(section.id)">
      <SidebarSections
        v-if="section.folders"
        :sections="section.folders"
        :collapsed="collapsed"
        :blocked="blocked"
      >
        <template #header="header">
          <slot
            name="header"
            v-bind="header"
          />
        </template>
        <template #default="child">
          <slot v-bind="child" />
        </template>
      </SidebarSections>
      <slot
        v-else
        :section="section"
      />
    </Collapse>
  </section>
</template>
