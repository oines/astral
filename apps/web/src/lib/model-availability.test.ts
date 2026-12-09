import { describe, expect, it } from 'vitest'
import { findModelProfile, modelDisplayName, modelProviderName, modelUnavailableLabel } from './model-availability'

describe('model display and availability helpers', () => {
  const models = [
    { id: 'model_1', name: 'DeepSeek V4.1 Flash 1017', provider_name: 'OpenCode Go' },
    { id: 'model_2', name: 'Local Model', provider_name: '' },
  ]

  it('formats provider and model name for known profiles and versioned refs', () => {
    expect(modelProviderName(models, 'model_1')).toBe('OpenCode Go / DeepSeek V4.1 Flash 1017')
    expect(modelProviderName(models, 'model_1~3~5')).toBe('OpenCode Go / DeepSeek V4.1 Flash 1017')
    expect(modelDisplayName(models, 'model_1')).toBe('DeepSeek V4.1 Flash 1017')
    expect(modelDisplayName(models, 'model_1~3~5')).toBe('DeepSeek V4.1 Flash 1017')
  })

  it('omits empty provider names and falls back to raw ID only for provider/name display', () => {
    expect(modelProviderName(models, 'model_2')).toBe('Local Model')
    expect(modelDisplayName(models, 'model_2')).toBe('Local Model')
    expect(modelProviderName(models, 'model_deleted')).toBe('model_deleted')
    expect(modelDisplayName(models, 'model_deleted')).toBe('')
    expect(modelProviderName(undefined, 'model_deleted')).toBe('model_deleted')
    expect(findModelProfile(models, '')).toBeUndefined()
  })

  it('maps known unavailability reasons through i18n keys', () => {
    const t = (key: string) => key
    expect(modelUnavailableLabel('model_missing', t)).toBe('modelUnavailable_model_missing')
    expect(modelUnavailableLabel('custom_error', t)).toBe('custom_error')
    expect(modelUnavailableLabel(undefined, t)).toBe('unavailable')
  })
})
