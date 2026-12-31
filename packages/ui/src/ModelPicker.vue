<script setup lang="ts">
import { computed, nextTick, onDeactivated, ref, useId, watch } from 'vue'
import { Check, ChevronDown, ChevronRight, Search } from '@astral/icons'
import { PopoverRoot, PopoverTrigger, PopoverPortal, PopoverContent } from 'reka-ui'
import Collapse from './Collapse.vue'
import ReasoningChoices from './ReasoningChoices.vue'
import OverflowName from './OverflowName.vue'
import { useModelPicker, type PickerGroup, type PickerModel } from './model-picker'

const props = defineProps<{
  modelValue: string
  models: PickerModel[]
  groups?: PickerGroup[]
  reasoningValue: string
  reasoningOptions: Array<{ value: string; label: string }>
  labels: { picker?: string; model: string; provider: string; reasoning: string; search: string; empty: string; unavailable: string; previous: string; next: string }
  busy?: boolean
  closeOnSelect?: boolean
  side?: 'top' | 'bottom'
  align?: 'start' | 'end'
}>()
defineSlots<{
  default(): unknown
  quota?(props: { group: string; groupLabel: string; part: 'summary' | 'details' | 'refresh' }): unknown
}>()
const emit = defineEmits<{ 'update:modelValue': [value: string]; 'update:reasoningValue': [value: string] }>()
const open = defineModel<boolean>('open', { default: false })
const { search, groups, active, current, expanded, expandedGroup, shortcuts, rows, reset, browse, activate } = useModelPicker(props)
// Keep the previous content in the mobile strip until Collapse finishes closing.
const stripGroup = computed<PickerGroup | undefined>(previous => expandedGroup.value ?? previous)
const narrow = ref(false)
const providerHeading = useId()
const providerListId = useId()
const modelHeading = useId()
const field = ref<HTMLInputElement>()
const providers = ref<HTMLElement>()
const list = ref<HTMLElement>()
const canPageBack = ref(false)
const canPageForward = ref(false)

// Swiping and paging move only the viewport. Derive both arrows from the
// actual edges so a partial last page, resize or search stays in sync.
watch([providers, narrow, () => groups.value.length], ([strip, mobile], _, cleanup) => {
  if (!strip || !mobile) return
  const updateEdges = () => {
    const end = strip.scrollWidth - strip.clientWidth
    canPageBack.value = end > 1 && strip.scrollLeft > 1
    canPageForward.value = end > 1 && strip.scrollLeft < end - 1
  }
  const observer = new ResizeObserver(updateEdges)
  observer.observe(strip)
  strip.addEventListener('scroll', updateEdges, { passive: true })
  updateEdges()
  cleanup(() => {
    observer.disconnect()
    strip.removeEventListener('scroll', updateEdges)
  })
}, { flush: 'post' })

function pageProviders(direction: -1 | 1) {
  const strip = providers.value
  if (!strip) return
  const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  strip.scrollBy({ left: direction * strip.clientWidth, behavior: reduced ? 'instant' : 'smooth' })
}

function chooseModel(value: string) {
  if (props.busy) return
  emit('update:modelValue', value)
  if (props.closeOnSelect) open.value = false
}
function reveal(element?: HTMLElement | null) {
  element?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}
function showSelection() {
  reveal(providers.value?.querySelector<HTMLElement>('.browsing'))
  reveal(list.value?.querySelector<HTMLElement>('.selected'))
}
function onOpen(event: Event) {
  event.preventDefault()
  if (window.matchMedia('(pointer: coarse)').matches) {
    list.value?.focus({ preventScroll: true })
  } else field.value?.focus({ preventScroll: true })
  void nextTick(showSelection)
}
watch(open, (value, _, cleanup) => {
  if (!value) return
  reset()
  const mobile = window.matchMedia('(max-width: 539px)')
  const resize = () => { narrow.value = mobile.matches }
  resize()
  mobile.addEventListener('change', resize)
  cleanup(() => mobile.removeEventListener('change', resize))
})
watch([() => active.value?.id, search], () => {
  if (!list.value) return
  list.value.scrollTop = 0
  showSelection()
}, { flush: 'post' })
// Follow only the growing edge of a disclosure near the bottom of its
// own pane. Scrolling the page or jumping after the transition feels abrupt.
function followExpansion(pane: HTMLElement | undefined, selector: string, cleanup: (fn: () => void) => void) {
  const row = pane?.querySelector<HTMLElement>(selector)
  if (!pane || !row) return
  const observer = new ResizeObserver(() => {
    const bounds = pane.getBoundingClientRect()
    const item = row.getBoundingClientRect()
    const overflow = item.bottom - bounds.bottom + 6
    if (overflow > 0 && item.top > bounds.top) pane.scrollTop += Math.min(overflow, item.top - bounds.top)
  })
  observer.observe(row)
  const stop = () => observer.disconnect()
  const timer = setTimeout(stop, 300)
  cleanup(() => { clearTimeout(timer); stop() })
}
watch([expanded, narrow], ([id, mobile], _, cleanup) => {
  if (mobile) reveal(providers.value?.querySelector<HTMLElement>('.browsing'))
  else if (id) followExpansion(providers.value, '.expanded', cleanup)
}, { flush: 'post' })
watch(() => props.modelValue, (_, __, cleanup) => {
  showSelection()
  followExpansion(list.value, '.selected', cleanup)
}, { flush: 'post' })
onDeactivated(() => { open.value = false })

function navigate(event: KeyboardEvent) {
  if (event.isComposing || event.ctrlKey || event.altKey || event.metaKey || event.shiftKey) return
  const target = event.target as HTMLElement
  const inSearch = target === field.value
  const inProviders = providers.value?.contains(target)
  const inModels = list.value?.contains(target)
  if (!inSearch && !inProviders && !inModels) return
  const key = event.key
  if (!['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight', 'Enter'].includes(key)) return
  const names = [...(providers.value?.querySelectorAll<HTMLButtonElement>('.provider-name') || [])]
  const choices = [...(list.value?.querySelectorAll<HTMLButtonElement>('.model-name:enabled') || [])]
  const activeProvider = names.find(button => button.ariaPressed === 'true')
  const selected = choices.find(button => button.ariaPressed === 'true')
  let next: HTMLElement | undefined
  if (key === 'ArrowDown' || key === 'ArrowUp') {
    const items = inProviders ? names : choices
    const row = target.closest('.provider-row, .model-row')
    const index = items.findIndex(button => row?.contains(button))
    const step = key === 'ArrowDown' ? 1 : -1
    const position = index < 0 ? (step > 0 ? 0 : items.length - 1) : index + step
    next = items[position]
    if (next && inProviders) browse(groups.value[position]!.id)
    if (!next && key === 'ArrowUp') next = field.value
  } else if (!inSearch && (key === 'ArrowLeft' || key === 'ArrowRight')) {
    if (key === 'ArrowLeft' && inModels) next = activeProvider
    else if (key === 'ArrowRight' && inProviders) next = selected ?? choices[0]
  } else if (key === 'Enter' && inSearch) {
    choices[0]?.click()
    next = choices[0]
  } else return
  if (next) {
    event.preventDefault()
    next.focus()
  }
}
</script>

<template>
  <div class="model-selection">
    <PopoverRoot v-model:open="open">
      <PopoverTrigger as-child>
        <slot />
      </PopoverTrigger>
      <PopoverPortal>
        <PopoverContent
          class="popover model-picker-panel"
          :aria-label="labels.picker || labels.model"
          :side="side || 'top'"
          :align="align || 'end'"
          :side-offset="8"
          :collision-padding="12"
          :style="{ '--picker-rows': rows }"
          @open-auto-focus="onOpen"
          @keydown="navigate"
        >
          <div class="picker-search">
            <Search aria-hidden="true" />
            <input
              ref="field"
              v-model="search"
              type="search"
              autocomplete="off"
              :aria-label="labels.search"
              :placeholder="labels.search"
            >
          </div>
          <div
            v-if="shortcuts.length"
            class="shortcuts"
          >
            <button
              v-for="model in shortcuts"
              :key="model.value"
              type="button"
              class="model-name"
              :aria-pressed="model.value === modelValue"
              :disabled="busy || model.disabled"
              @click="chooseModel(model.value)"
            >
              <span>{{ model.label }}</span>
              <Check
                v-if="model.value === modelValue"
                aria-hidden="true"
              />
            </button>
          </div>
          <div
            v-show="groups.length"
            class="picker-panes"
          >
            <div class="pane-heading provider-heading">
              <span :id="providerHeading">{{ labels.provider }}</span>
              <div
                v-if="narrow && (canPageBack || canPageForward)"
                class="provider-pages"
              >
                <button
                  type="button"
                  :disabled="!canPageBack"
                  :aria-label="labels.provider + ' · ' + labels.previous"
                  :aria-controls="providerListId"
                  @click="pageProviders(-1)"
                >
                  <ChevronRight aria-hidden="true" />
                </button>
                <button
                  type="button"
                  :disabled="!canPageForward"
                  :aria-label="labels.provider + ' · ' + labels.next"
                  :aria-controls="providerListId"
                  @click="pageProviders(1)"
                >
                  <ChevronRight aria-hidden="true" />
                </button>
              </div>
            </div>
            <div
              :id="providerListId"
              ref="providers"
              class="provider-list"
              role="group"
              :aria-labelledby="providerHeading"
              :style="{ '--provider-count': groups.length }"
            >
              <div
                v-for="group in groups"
                :key="group.id"
                class="provider-row"
                :class="{ browsing: group.id === active?.id, expanded: group.id === expanded }"
              >
                <div class="provider-header">
                  <button
                    type="button"
                    class="provider-name"
                    :aria-pressed="group.id === active?.id"
                    :aria-current="group.id === current || undefined"
                    :aria-expanded="group.id === active?.id && group.hasDetails ? group.id === expanded : undefined"
                    @click="activate(group)"
                  >
                    <OverflowName
                      v-if="group.id === active?.id"
                      class="provider-label"
                    >
                      {{ group.label }}
                    </OverflowName>
                    <span
                      v-else
                      class="provider-label"
                    >{{ group.label }}</span>
                    <span
                      v-if="!narrow && expanded === group.id"
                      class="provider-chevron"
                      aria-hidden="true"
                    >
                      <ChevronDown />
                    </span>
                    <slot
                      v-else-if="group.hasDetails"
                      name="quota"
                      :group="group.id"
                      :group-label="group.label"
                      part="summary"
                    />
                  </button>
                  <div
                    v-if="!narrow && expanded === group.id"
                    class="provider-refresh"
                  >
                    <slot
                      name="quota"
                      :group="group.id"
                      :group-label="group.label"
                      part="refresh"
                    />
                  </div>
                </div>
                <Collapse
                  v-if="!narrow && group.hasDetails"
                  :open="expanded === group.id"
                >
                  <div class="provider-details">
                    <slot
                      name="quota"
                      :group="group.id"
                      :group-label="group.label"
                      part="details"
                    />
                  </div>
                </Collapse>
              </div>
            </div>
            <Collapse
              v-if="narrow"
              class="strip-details"
              :open="!!expandedGroup"
            >
              <div
                v-if="stripGroup"
                class="provider-details"
              >
                <div class="strip-caption">
                  <OverflowName :key="stripGroup.id">
                    {{ stripGroup.label }}
                  </OverflowName>
                  <div class="provider-refresh">
                    <slot
                      name="quota"
                      :group="stripGroup.id"
                      :group-label="stripGroup.label"
                      part="refresh"
                    />
                  </div>
                </div>
                <slot
                  name="quota"
                  :group="stripGroup.id"
                  :group-label="stripGroup.label"
                  part="details"
                />
              </div>
            </Collapse>
            <div
              :id="modelHeading"
              class="pane-heading model-heading"
            >
              {{ labels.model }}<span class="sr-only"> · {{ active?.label }}</span>
            </div>
            <div
              ref="list"
              class="model-list"
              tabindex="-1"
              role="group"
              :aria-labelledby="modelHeading"
            >
              <p
                v-if="!active?.models.length"
                class="picker-empty"
              >
                {{ labels.unavailable }}
              </p>
              <div
                v-for="model in active?.models"
                :key="model.value"
                class="model-row"
                :class="{ selected: model.value === modelValue }"
              >
                <button
                  type="button"
                  class="model-name"
                  :aria-pressed="model.value === modelValue"
                  :disabled="busy || model.disabled"
                  @click="chooseModel(model.value)"
                >
                  <OverflowName v-if="model.value === modelValue">
                    {{ model.label }}
                  </OverflowName>
                  <span v-else>{{ model.label }}</span>
                  <Check
                    v-if="model.value === modelValue"
                    aria-hidden="true"
                  />
                </button>
                <Transition name="level-reveal">
                  <div
                    v-if="model.value === modelValue && reasoningOptions.length"
                    class="model-levels"
                  >
                    <div class="levels-clip">
                      <ReasoningChoices
                        :value="reasoningValue"
                        :options="reasoningOptions"
                        :labels="labels"
                        :busy="busy"
                        @choose="emit('update:reasoningValue', $event)"
                      />
                    </div>
                  </div>
                </Transition>
              </div>
            </div>
          </div>
          <p
            v-if="!groups.length"
            class="picker-empty"
          >
            {{ labels.empty }}
          </p>
        </PopoverContent>
      </PopoverPortal>
    </PopoverRoot>
  </div>
</template>

<style scoped>
:global(.popover.model-picker-panel) {
  --picker-row: 40px;
  --row-gap: 4px;
  --heading-height: 28px;
  z-index: 100;
  display: flex;
  flex-direction: column;
  width: 600px;
  padding: 0;
  overflow: hidden;
  max-height: min(480px, var(--reka-popover-content-available-height));
  font-size: 13px;
  line-height: 20px;
}
.picker-search {
  display: flex;
  align-items: center;
  gap: 9px;
  flex: none;
  padding: 6px 16px;
  border-bottom: var(--hairline) solid var(--panel-line);
}
.picker-search svg { width: 16px; height: 16px; color: var(--muted); }
.picker-search input[type='search'] {
  min-width: 0;
  height: var(--control-height);
  background: transparent !important;
  box-shadow: none !important;
  border: none !important;
  padding: 0 !important;
  outline: none;
}
.picker-search:focus-within svg { color: var(--ink); }
.shortcuts { padding: 5px 6px; border-bottom: var(--hairline) solid var(--panel-line); overflow-y: auto; max-height: 30%; flex: none; }
.picker-panes, .model-picker-panel > .picker-empty {
  height: calc(var(--heading-height) + var(--picker-rows) * var(--picker-row) + 12px - var(--row-gap));
  min-height: 0;
}
.picker-panes {
  display: grid;
  grid-auto-flow: column;
  grid-template-columns: clamp(268px, 46%, 276px) minmax(0, 1fr);
  grid-template-rows: var(--heading-height) minmax(0, 1fr);
}
.pane-heading {
  flex: none;
  height: var(--heading-height);
  padding: 10px 16px 0;
  color: var(--muted);
  font-size: 12px;
  font-weight: 500;
  line-height: 18px;
  white-space: nowrap;
}
.picker-empty { text-align: center; padding: 24px 10px; color: var(--muted); }
.provider-list, .model-list {
  min-width: 0;
  min-height: 0;
  overflow: auto;
  scrollbar-gutter: stable;
  overscroll-behavior: contain;
  padding: 6px;
  scroll-padding: 6px;
  outline: none;
}
.provider-heading, .provider-list { border-right: var(--hairline) solid var(--panel-line); }
.provider-list { overflow-anchor: none; }
.provider-row, .model-row {
  border-radius: var(--radius-control);
}
.provider-row + .provider-row, .model-row + .model-row, .shortcuts .model-name + .model-name {
  margin-block-start: var(--row-gap);
}
.browsing, .selected {
  background: var(--surface);
  transition: background-color var(--motion-fast) ease;
}
.provider-header { position: relative; }
.provider-name, .model-name {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: calc(var(--picker-row) - var(--row-gap));
  min-width: 0;
  padding: 8px 10px;
  text-align: left;
  white-space: nowrap;
  line-height: 20px;
  font-size: 13px;
  border-radius: var(--radius-control);
  background: transparent;
}
.provider-label, .model-name > span {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.provider-name[aria-current='true']::before {
  content: '';
  position: absolute;
  inset: calc(50% - 7px) auto auto 0;
  height: 14px;
  width: 3px;
  background: var(--control-active);
  border-radius: 2px;
}
.provider-chevron {
  flex: 0 0 68px;
  display: flex;
  justify-content: flex-end;
  color: var(--muted);
}
.provider-chevron svg { width: 16px; height: 16px; transform: rotate(180deg); }
.provider-refresh { position: absolute; inset: 0 36px 0 auto; width: 36px; }
.provider-refresh, .provider-chevron { animation: picker-fade var(--motion-fast) var(--ease-out); }
.provider-details { padding: 3px 10px 10px; }
.provider-details:empty { display: none; }
.provider-name:focus-visible, .model-name:focus-visible { outline-offset: -2px; }
.model-name[aria-pressed='true'], .provider-name[aria-pressed='true'] { font-weight: 550; }
.model-name > svg { width: 15px; height: 15px; stroke-width: 2; }
.provider-row:has(.provider-name:active), .model-row:has(.model-name:active:not(:disabled)), .shortcuts .model-name:active:not(:disabled) {
  background: var(--selected);
  transition: none;
}
.model-levels { display: grid; grid-template-rows: 1fr; }
.levels-clip { min-height: 0; min-width: 0; overflow: hidden; }
.level-reveal-enter-active, .level-reveal-leave-active {
  transition: grid-template-rows var(--motion-normal) var(--ease-out), opacity var(--motion-fast) ease;
}
.level-reveal-enter-from, .level-reveal-leave-to { grid-template-rows: 0fr; opacity: 0; }
.level-reveal-leave-active { pointer-events: none; }
@keyframes picker-fade { from { opacity: 0; } }
@media (pointer: coarse) {
  :global(.popover.model-picker-panel) { --picker-row: 44px; }
  .provider-refresh { width: 40px; inset-inline-end: 38px; }
  .picker-search input[type='search'] { font-size: 16px !important; }
}
@media (max-width: 539px) {
  :global(.popover.model-picker-panel) { width: calc(100vw - 24px); }
  .picker-panes { display: flex; flex-direction: column; height: clamp(330px, 56dvh, 428px); }
  .provider-heading {
    position: relative;
    height: 34px;
    padding-block: 12px 4px;
    border-right: none;
  }
  .provider-pages { position: absolute; inset: 0 4px auto auto; display: flex; z-index: 1; }
  .provider-pages button {
    display: grid;
    place-items: center;
    width: 40px;
    height: 40px;
    color: var(--ink);
    border-radius: var(--radius-control);
    outline-offset: -3px;
  }
  .provider-pages button:disabled { opacity: .28; cursor: default; }
  .provider-pages button:active:not(:disabled) { background: var(--surface); }
  .provider-pages svg { width: 16px; height: 16px; }
  .provider-pages button:first-child svg { transform: rotate(180deg); }
  .provider-list {
    --columns: min(3, var(--provider-count));
    /* Match the side padding so adjacent highlights stop outside the strip. */
    --row-gap: 6px;
    display: flex;
    gap: var(--row-gap);
    flex: none;
    scroll-snap-type: x mandatory;
    overflow-y: hidden;
    scrollbar-gutter: auto;
    border-right: none;
    border-bottom: var(--hairline) solid var(--panel-line);
    scrollbar-width: thin;
  }
  @media (min-width: 480px) {
    .provider-list { --columns: min(4, var(--provider-count)); }
  }
  .provider-row {
    flex: 0 0 calc((100% + var(--row-gap)) / var(--columns) - var(--row-gap));
    min-width: 0;
    scroll-snap-align: start;
  }
  .provider-name {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: 20px 16px;
    gap: 0;
    padding-block: 6px;
    --quota-align: left;
  }
  .provider-name[aria-current='true']::before { top: 9px; }
  .provider-row + .provider-row { margin-block-start: 0; }
  .strip-details { flex-shrink: 0; max-height: 48%; }
  .strip-details :deep(.collapse-inner) { overflow-y: auto; scrollbar-gutter: stable; }
  .provider-details { padding: 0 16px 8px; border-bottom: var(--hairline) solid var(--panel-line); }
  .strip-caption { display: flex; align-items: center; justify-content: space-between; gap: 8px; font-weight: 500; }
  .strip-caption .provider-refresh { position: static; flex: 0 0 40px; height: 40px; margin-inline-end: -12px; }
  .model-list { flex: 1; }
}
</style>
