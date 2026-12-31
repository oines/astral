import type { AstralCoreReasoningOptions as Reasoning } from '@astral/sdk'
import type { Profile } from './types'
import { object } from './api'

export type ModelSelection = { profile_id: string; reasoning?: Reasoning }

export function reasoningSelection(value: string, profile?: Profile): Reasoning | undefined {
  if (value === 'inherit') return undefined
  const option = profile?.reasoning_controls?.options.find(option => option.id === value)
  return option ? { ...option.value } : undefined
}

function sameSelection(a: Reasoning, b: Reasoning) {
  return a.enabled === b.enabled && a.effort === b.effort && a.budget_tokens === b.budget_tokens
}

function selectionLabel(value: Reasoning, t: (key: string) => string) {
  if (value.enabled === false) return t('off')
  if (value.budget_tokens !== undefined) return `${t('reasoningBudget')} · ${value.budget_tokens.toLocaleString()}`
  if (value.effort) return value.effort
  if (value.enabled === true) return t('on')
  return t('interfaceDefault')
}

function reasoningDefaults(profile?: Profile) {
  return object(object(({ ...profile?.recommendations, ...profile?.overrides }).defaults).reasoning) as Reasoning
}

// The picker highlights the effective level without turning an inherited
// value into a per-session override. Explicit API defaults have no level.
export function modelReasoningLevels(profile?: Profile, reasoning?: Reasoning) {
  const effective = reasoning ?? reasoningDefaults(profile)
  const levels = (profile?.reasoning_controls?.options ?? []).filter(option =>
    option.id.startsWith('effort:') && option.value.effort && !/^(auto|default)$/i.test(option.value.effort),
  )
  const selected = effective.enabled === false || effective.budget_tokens !== undefined ? undefined
    : levels.find(option => option.value.effort === effective.effort)
  return {
    value: selected?.id ?? '',
    label: selected?.value.effort ?? '',
    options: levels.map(option => ({ value: option.id, label: option.id.slice(7) })),
  }
}

export function modelReasoning(profile: Profile | undefined, reasoning: Reasoning | undefined, t: (key: string) => string, config: { inherit?: boolean; inheritLabel?: string } = {}) {
  const inherit = config.inherit !== false
  const controls = profile?.reasoning_controls
  const defaults = reasoningDefaults(profile)
  const defaultLabel = config.inheritLabel ?? selectionLabel(defaults, t)
  const hasDefaults = defaults.enabled !== undefined || !!defaults.effort || defaults.budget_tokens !== undefined
  const available = !!controls && (!inherit || controls.options.some(option => option.id !== 'interface-default') || !!controls.budget || reasoning !== undefined || hasDefaults)
  const options = available ? [
    ...(inherit ? [{ value: 'inherit', label: config.inheritLabel ?? `${t('default')} · ${defaultLabel}` }] : []),
    ...controls.options.map(option => ({ value: option.id, label: option.id.startsWith('effort:') ? option.id.slice(7) : option.id === 'interface-default' ? t('interfaceDefault') : t(option.id) })),
  ] : []
  const selected = reasoning ? controls?.options.find(option => sameSelection(option.value, reasoning)) : undefined
  const validBudget = !!controls?.budget && reasoning?.budget_tokens !== undefined && Number.isInteger(reasoning.budget_tokens) && (controls.budget.min === undefined || reasoning.budget_tokens >= controls.budget.min) && (controls.budget.max === undefined || reasoning.budget_tokens <= controls.budget.max) && reasoning.enabled === undefined && !reasoning.effort
  const value = reasoning === undefined ? inherit ? 'inherit' : 'interface-default' : selected?.id || (validBudget ? 'budget' : 'unavailable')
  const label = reasoning === undefined ? inherit ? defaultLabel : t('interfaceDefault') : selected ? options.find(option => option.value === selected.id)?.label || selectionLabel(reasoning, t) : validBudget ? selectionLabel(reasoning, t) : `${selectionLabel(reasoning, t)} · ${t('reasoningUnavailable')}`
  return { value, label, options, budget: available ? controls?.budget : undefined }
}
