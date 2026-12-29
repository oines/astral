import { contextBridge, ipcRenderer, webUtils } from 'electron'
import type { DesktopUpdateState } from '../shared/updates'
import type { DesktopFileTarget } from '../shared/files'

contextBridge.exposeInMainWorld('astralDesktop', {
  platform: process.platform,
  preferences: (value: { keepRunning: boolean; loginStart: boolean }) => ipcRenderer.invoke('astral:preferences', value),
  openExternal: (url: string) => ipcRenderer.invoke('astral:open-external', url),
  appearance: (dark: boolean) => ipcRenderer.invoke('astral:appearance', dark),
  files: {
    async originalPath(file: File, computerID: string, bootID: string) {
      // File objects belong to Chromium. Never accept a renderer-supplied
      // pathname or transfer the contents across the Electron IPC boundary.
      const path = webUtils.getPathForFile(file)
      if (!path) return undefined
      return ipcRenderer.invoke('astral:files-original-path', { computerID, bootID, path, size: file.size, modified: file.lastModified })
    },
    canReveal: (target: DesktopFileTarget) => ipcRenderer.invoke('astral:files-can-reveal', target),
    reveal: (target: DesktopFileTarget) => ipcRenderer.invoke('astral:files-reveal', target),
  },
  updates: {
    state: () => ipcRenderer.invoke('astral:update-state'),
    check: () => ipcRenderer.invoke('astral:update-check'),
    update: () => ipcRenderer.invoke('astral:update'),
    onState: (callback: (state: DesktopUpdateState) => void) => {
      const listener = (_event: Electron.IpcRendererEvent, state: DesktopUpdateState) => callback(state)
      ipcRenderer.on('astral:update-state', listener)
      return () => ipcRenderer.removeListener('astral:update-state', listener)
    },
  },
  onSettings: (callback: () => void) => {
    const listener = () => callback()
    ipcRenderer.on('astral:open-settings', listener)
    return () => ipcRenderer.removeListener('astral:open-settings', listener)
  },
})
