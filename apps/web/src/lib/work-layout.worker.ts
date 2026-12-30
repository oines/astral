import { layoutWork, type WorkMeasurements, type WorkPoint, type WorkViewport } from './work-layout'

const measurements: WorkMeasurements = { width: 0, height: 0, blocks: new Map() }
self.onmessage = ({ data }: MessageEvent<{ points: WorkPoint[]; view: WorkViewport; columns: number; serial: number; folded?: string[] }>) => {
  const layout = layoutWork(data.points, data.view, data.columns, data.folded, measurements)
  self.postMessage({ layout, serial: data.serial })
}
