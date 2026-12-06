/* eslint-disable vue/one-component-per-file -- Shared controls are isolated renderer stubs. */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, defineComponent, getCurrentInstance, h, reactive } from 'vue'
import { renderToString } from 'vue/server-renderer'
import type { AstralCoreModelsIntegrationProviderPreset as Preset } from '@astral/sdk'
import type { Provider } from '../../lib/types'
import type { SettingsOperation } from '../../lib/settings-mutations'
import ProviderForm from './ProviderForm.vue'

const fixture = vi.hoisted(() => ({
  choose: undefined as ((protocol: string) => void) | undefined,
  submit: undefined as (() => Promise<void>) | undefined,
  save: vi.fn(async ({ body }: { body: Provider }) => ({ data: body })),
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@astral/sdk', async importOriginal => ({ ...await importOriginal<object>(), saveProvider: fixture.save }))
vi.mock('../../composables/useSettingsSave', () => ({
  useSettingsSave: () => {
    const forms = new Map<string, object>()
    return {
      form: <T extends object>(key: string, create: () => T) => {
        if (!forms.has(key)) forms.set(key, reactive(create()))
        return forms.get(key)!
      },
      run: (_key: string, _field: string, operation: SettingsOperation) => operation.write(),
      state: () => ({ status: 'idle' }),
      confirm: vi.fn(),
      discardForm: (key: string) => forms.delete(key),
    }
  },
}))
vi.mock('@astral/ui', () => ({
  Button: defineComponent({ setup: (_props, { slots }) => () => h('button', slots.default?.()) }),
  SettingsSection: defineComponent({ setup: (_props, { slots }) => () => h('section', slots.default?.()) }),
  SettingsRow: defineComponent({ setup: (_props, { slots }) => () => h('div', slots.default?.()) }),
  Select: defineComponent({
    props: { label: { type: String, required: true } },
    emits: ['update:modelValue'],
    setup(props, { emit }) {
      if (props.label === 'protocol') {
        fixture.choose = protocol => emit('update:modelValue', protocol)
        const form = getCurrentInstance()!.root as unknown as { setupState: { submit: () => Promise<void> } }
        fixture.submit = form.setupState.submit
      }
      return () => null
    },
  }),
}))
vi.mock('./ReasoningFormatSelect.vue', () => ({ default: { render: () => null } }))
vi.mock('./SettingsFeedback.vue', () => ({ default: { render: () => null } }))

beforeEach(() => {
  fixture.choose = undefined
  fixture.submit = undefined
  fixture.save.mockClear()
})

describe('Provider protocol selection', () => {
  it.each([
    { presetDialect: 'deepseek', protocol: 'openai-responses', dialect: 'deepseek' },
    { presetDialect: 'deepseek', protocol: 'openai-completions', dialect: 'deepseek' },
    { presetDialect: 'qwen', protocol: 'openai-completions', dialect: 'qwen' },
    { presetDialect: 'qwen', protocol: 'openai-responses', dialect: 'openai' },
    { presetDialect: 'anthropic', protocol: 'openai-completions', dialect: 'compatible' },
    { presetDialect: 'google', protocol: 'openai-completions', dialect: 'compatible' },
    { presetDialect: 'deepseek', protocol: 'anthropic-messages', dialect: 'anthropic' },
    { presetDialect: 'deepseek', protocol: 'google-generative-ai', dialect: 'google' },
    { presetDialect: undefined, protocol: 'openai-completions', dialect: 'compatible' },
  ])('saves $protocol as $dialect for a $presetDialect preset', async ({ presetDialect, protocol, dialect }) => {
    const preset: Preset | undefined = presetDialect ? {
      id: presetDialect, name: presetDialect, icon: '', category: 'provider', auth: 'optional_key',
      protocol: 'openai-completions', dialect: presetDialect, base_url: 'https://example.test',
    } : undefined
    await renderToString(createSSRApp(ProviderForm, { preset }))
    fixture.choose!('google-generative-ai')
    fixture.choose!('anthropic-messages')
    fixture.choose!(protocol)
    await fixture.submit!()
    expect(fixture.save).toHaveBeenCalledExactlyOnceWith({ body: expect.objectContaining({ protocol, dialect }) })
  })
})
