import { createRenderer, ssrContextKey, type Component } from 'vue'

const renderer = createRenderer<object, object>({
  createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
  insert() {}, remove() {}, setText() {}, setElementText() {},
  parentNode: () => null, nextSibling: () => null, patchProp() {},
})

export function mountComponent(component: Component) {
  const app = renderer.createApp(component)
  app.provide(ssrContextKey, {})
  const instance = app.mount({})
  return { instance, unmount: () => app.unmount() }
}
