import { fileReferenceID, fileURL } from './api'
import { parseComputerFile, previewFileURL } from './computer-file'

export function replyImage(src: string, sessionID: string) {
  const file = parseComputerFile(src)
  if (file) return { file, src: previewFileURL(file, sessionID), downloadUrl: previewFileURL(file, sessionID, true) }
  const id = fileReferenceID(src)
  if (id && id !== '.' && id !== '..') return { file: { id }, src: fileURL(id, sessionID), downloadUrl: fileURL(id, sessionID, true) }
}

// The renderer accepts image references, never arbitrary authenticated API
// URLs. The host resolves Computer paths using the owning session.
export function liveImage(src: string, sessionID: string, origin: string) {
  if (/^astral-file:\/\/[A-Za-z0-9_-]+(?:\?path=|\/[A-Za-z0-9_-]+$)/.test(src)) return replyImage(src, sessionID)
  if (!/^https?:\/\//i.test(src)) return
  try {
    const url = new URL(src)
    if (url.username || url.password || url.origin === origin) return
    return { src: url.href, downloadUrl: url.href, file: undefined }
  } catch { return }
}
