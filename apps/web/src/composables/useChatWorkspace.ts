import { useAstralHost } from '../host'
import { computerFileURI, type ComputerFile } from '../lib/computer-file'
import { useSurfaceStore } from '../stores/surface'

/** Access the current ChatPage's right panel. Content belongs to the host's
 * workspace-tab slot. Tab IDs are local to the current conversation. */
export function useChatWorkspace() {
  const surface = useSurfaceStore()
  const { features } = useAstralHost()
  const find = (id: string) => surface.tabs.find(tab => tab.kind === 'host' && tab.id === id)
  return {
    get visible() { return !!surface.current },
    get activeTab() { return surface.current?.kind === 'host' ? surface.current.id : undefined },
    hasTab(id: string) { return !!find(id) },
    openTab({ id, title }: { id: string; title: string }) {
      surface.open({ kind: 'host', id, title })
    },
    closeTab(id: string) {
      const tab = find(id)
      if (tab) surface.closeTab(tab.key)
    },
    close: surface.close,
    /** Browsing requires an existing Session. Never changes its execution target. */
    openDirectory({ computer_id, path, title }: ComputerFile & { title: string }) {
      if (!surface.rootID || !features.files) return false
      const source = { computer_id, path }
      surface.open({ kind: 'directory', id: computerFileURI(source), title, source })
      return true
    },
  }
}
