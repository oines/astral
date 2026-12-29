import { layoutWork, type WorkPoint } from './work-layout'

self.onmessage = ({ data }: MessageEvent<{ points: WorkPoint[]; vertical: boolean; serial: number }>) => {
  self.postMessage({ layout: layoutWork(data.points, data.vertical), serial: data.serial })
}
