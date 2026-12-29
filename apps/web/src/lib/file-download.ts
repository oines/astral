import { previewFileURL, type ComputerFile } from './computer-file'

// Navigate directly to the authorized full-content response. The browser owns
// the transfer; no preview range or whole-file buffer is involved.
export function downloadComputerFile(file: ComputerFile, sessionID: string, name: string, resource = (path: string) => path) {
  const link = document.createElement('a')
  link.href = resource(previewFileURL(file, sessionID, true))
  link.download = name
  document.body.append(link)
  try { link.click() }
  finally { link.remove() }
}
