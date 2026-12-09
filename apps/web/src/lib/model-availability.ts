const reasons = new Set(['provider_missing', 'provider_disabled', 'model_disabled', 'model_missing', 'invalid_configuration', 'token_limits_unknown'])

export type ModelDisplayProfile = { id: string; name?: string; provider_name?: string }

export function modelUnavailableLabel(reason: string | undefined, t: (key: string) => string) {
  return reasons.has(reason || '') ? t(`modelUnavailable_${reason}`) : reason || t('unavailable')
}

export function findModelProfile<T extends ModelDisplayProfile>(models: ReadonlyArray<T> | undefined, id: string | undefined): T | undefined {
  if (!id || !models?.length) return undefined
  const direct = models.find(model => model.id === id)
  if (direct) return direct
  const separator = id.indexOf('~')
  if (separator > 0) {
    const baseID = id.slice(0, separator)
    return models.find(model => model.id === baseID)
  }
  return undefined
}

export function modelDisplayName(models: ReadonlyArray<ModelDisplayProfile> | undefined, id: string | undefined): string {
  return findModelProfile(models, id)?.name || ''
}

export function modelProviderName(models: ReadonlyArray<ModelDisplayProfile> | undefined, id: string | undefined): string {
  if (!id) return ''
  const profile = findModelProfile(models, id)
  if (!profile?.name) return id
  return profile.provider_name ? `${profile.provider_name} / ${profile.name}` : profile.name
}
