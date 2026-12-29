import { beforeEach, expect, it, vi } from 'vitest'
import type { DesktopFileBridge } from '../shared/files'

const stub = vi.hoisted(() => ({
  getPathForFile: vi.fn<(file: File) => string>(),
  invoke: vi.fn(),
  exposeInMainWorld: vi.fn<(name: string, api: { files: DesktopFileBridge }) => void>(),
}))
vi.mock('electron', () => ({
  contextBridge: { exposeInMainWorld: stub.exposeInMainWorld },
  ipcRenderer: { invoke: stub.invoke },
  webUtils: { getPathForFile: stub.getPathForFile },
}))
import './index'

const bridge = stub.exposeInMainWorld.mock.calls[0]![1].files
beforeEach(() => { stub.invoke.mockReset(); stub.getPathForFile.mockReset() })

it.each(['/Users/student/数据 + #1.png', '/home/student/line\nbreak 50%.png', 'C:\\实验\\file #2.png'])('only sends metadata for %j', async path => {
  const file = new File(['xyz'], 'file.png', { lastModified: 123 })
  stub.getPathForFile.mockReturnValue(path)
  stub.invoke.mockResolvedValue(path)
  await expect(bridge.originalPath(file, 'pc', 'boot')).resolves.toBe(path)
  expect(stub.getPathForFile).toHaveBeenCalledWith(file)
  expect(stub.invoke).toHaveBeenCalledExactlyOnceWith('astral:files-original-path', {
    computerID: 'pc', bootID: 'boot', path, size: 3, modified: 123,
  })
})

it('distinguishes a pathless screenshot from a failed native file check', async () => {
  const image = new File(['image'], 'image.png')
  stub.getPathForFile.mockReturnValue('')
  await expect(bridge.originalPath(image, 'pc', 'boot')).resolves.toBeUndefined()
  expect(stub.invoke).not.toHaveBeenCalled()
  stub.getPathForFile.mockReturnValue('/tmp/image.png')
  stub.invoke.mockRejectedValue(new Error('missing'))
  await expect(bridge.originalPath(image, 'pc', 'boot')).rejects.toThrow('missing')
})
