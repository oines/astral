import { expect, it } from 'vitest'
import { liveImage } from './reply-image'

const image = (uri: string) => liveImage(uri, 'chat/1', 'https://chat.example')

it('resolves both computer paths and file references in the owning session', () => {
  expect(image('astral-file://Mac_1?path=%2Ftmp%2Fa%20b.png')?.src).toBe('/api/v1/sessions/chat%2F1/computers/Mac_1/files/content?path=%2Ftmp%2Fa%20b.png')
  expect(image('astral-file://Mac_1/f_123')?.downloadUrl).toBe('/api/v1/files/f_123/content?session_id=chat%2F1&download=true')
  expect(image('https://cdn.example/x?foo=1')?.src).toBe('https://cdn.example/x?foo=1')
  expect(image('http://cdn.example/a.png')?.file).toBeUndefined()
})

it.each(['astral-file://a/', 'astral-file://pc/../../files', 'astral-file://pc/a/b', 'astral-file://pc?path=%',
  'https://chat.example/api/v1/files', 'https://user:password@cdn.example/a.png', '/api/files', '//example.com',
  'javascript:alert(1)', 'file:///a', 'data:image/png,AA', 'https://'])('rejects a non-image source %s', src => {
  expect(image(src)).toBeUndefined()
})
