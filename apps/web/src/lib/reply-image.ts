import { fileReferenceID, fileURL } from './api'
import { parseComputerFile, previewFileURL } from './computer-file'

export function replyImage(src: string, sessionID: string, resource = (path: string) => path) {
  const file = parseComputerFile(src)
  if (file) return { file, src: resource(previewFileURL(file, sessionID)), downloadUrl: resource(previewFileURL(file, sessionID, true)) }
  const id = fileReferenceID(src)
  if (id && id !== '.' && id !== '..') return { file: { id }, src: resource(fileURL(id, sessionID)), downloadUrl: resource(fileURL(id, sessionID, true)) }
}

// The renderer accepts image references, never arbitrary authenticated API
// URLs. The host resolves Computer paths using the owning session.
export function liveImage(src: string, sessionID: string, origin: string, resource = (path: string) => path, apiBase = '') {
  if (/^astral-file:\/\/[A-Za-z0-9_-]+(?:\?path=|\/[A-Za-z0-9_-]+$)/.test(src)) return replyImage(src, sessionID, resource)
  if (!/^https?:\/\//i.test(src)) return
  try {
    const url = new URL(src)
    if (url.username || url.password || url.origin === origin || url.origin === new URL(apiBase, origin).origin) return
    return { src: url.href, downloadUrl: url.href, file: undefined }
  } catch { return }
}
