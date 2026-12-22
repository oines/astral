import type { VNodeChild } from 'vue'

export interface LiveNode {
  type: string
  key?: string | number
  props: Readonly<Record<string, unknown>>
  children: readonly LiveChild[]
}

export type LiveChild = LiveNode | string
export interface EventActions {
  preventDefault: () => void
  stopPropagation: () => void
}
export interface EventBounds {
  x: number
  y: number
  top: number
  left: number
  right: number
  bottom: number
  width: number
  height: number
}
export type LiveEvent = (value?: unknown, actions?: EventActions, bounds?: () => EventBounds) => void | boolean
export type RenderImage = (src: string, alt: string, fit?: string, svg?: Readonly<Record<string, unknown>>) => VNodeChild
