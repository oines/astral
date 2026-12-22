import type { VNodeChild } from 'vue'

export interface LiveNode {
  type: string
  key?: string | number
  props: Readonly<Record<string, unknown>>
  children: readonly LiveChild[]
}

export type LiveChild = LiveNode | string
export type LiveEvent = (value?: unknown) => void | boolean
export type RenderImage = (src: string, alt: string, fit?: string, svg?: Readonly<Record<string, unknown>>) => VNodeChild
