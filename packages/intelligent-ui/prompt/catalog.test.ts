import { expect, it } from 'vitest'
import catalog from '../src/components/catalog.json'

// Rebuild the Go embed after changing the catalog with
// pnpm exec vitest run packages/intelligent-ui/prompt -u
it('keeps the model’s component signatures in sync with the renderer', async () => {
  const signatures = Object.entries(catalog).map(([name, props]) => `${name}(${props.join(', ')})`)
  await expect(signatures.join('\n') + '\n').toMatchFileSnapshot('../../../internal/harness/prompts/intelligent-ui-components.txt')
})
