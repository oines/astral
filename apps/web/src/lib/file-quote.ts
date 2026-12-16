import type { InjectionKey } from 'vue'
import type { PreviewFile } from './computer-file'

// Each quote is scoped to the source session. The caller restores focus
// only after a modal viewer or narrow workspace has dismissed its overlay.
export interface QuoteTarget {
  canQuote(sessionID: string): boolean
  quoteFile(sessionID: string, file: PreviewFile): (() => void) | undefined
}

export const quoteTarget: InjectionKey<QuoteTarget> = Symbol('quote-target')
