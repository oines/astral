import type { FileRef } from './types'
import { fileURL } from './api'

export type ComputerFile = Pick<FileRef, 'computer_id' | 'path'>
// A live path has no stored identity. Only a complete FileRef can be
// reused as an attachment without silently replacing the selected version.
export type PreviewFile = FileRef | (ComputerFile & { id?: never; display_name?: never; media_type?: never; version?: never; revision?: never })

export function parseComputerFile(uri: string): ComputerFile | undefined {
  const match = /^astral-file:\/\/([A-Za-z0-9_-]+)\?path=([^&#]+)$/.exec(uri)
  if (!match) return
  try {
    const path = decodeURIComponent(match[2]!.replace(/\+/g, ' '))
    if (path && !path.includes('\u0000')) return { computer_id: match[1]!, path }
  } catch { /* Incomplete or malformed percent escape. */ }
}

export function canOpenFile(uri: string, features: { attachments: boolean; files: boolean }) {
  return parseComputerFile(uri) ? features.files : features.attachments
}

export function computerFileURI(file: ComputerFile) {
  return `astral-file://${file.computer_id}?path=${encodeURIComponent(file.path)}`
}

export function previewFileURL(file: PreviewFile, sessionID: string, download = false) {
  if (file.id) return fileURL(file.id, sessionID, download)
  const path = `/api/v1/sessions/${encodeURIComponent(sessionID)}/computers/${encodeURIComponent(file.computer_id)}/files/content`
  return `${path}?path=${encodeURIComponent(file.path)}${download ? '&download=1' : ''}`
}
