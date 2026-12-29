/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { expect, it, vi } from 'vitest'

import { readEvents } from '../dubias-events'

const started =
  'event: started\r\ndata: {"seq":1,"model":"模型","group":"测试"}\r\n\r\n'
const done =
  'event: done\ndata: {"seq":2,"quota":0,"extra":0,"incomplete":false,"samples":[]}\n\n'

function fragmented(text: string) {
  return new ReadableStream<Uint8Array>({
    start(controller) {
      for (const byte of new TextEncoder().encode(text)) {
        controller.enqueue(Uint8Array.of(byte))
      }
      controller.close()
    },
  })
}
it('reassembles split UTF-8 and CRLF frames and ignores heartbeats', async () => {
  const notify = vi.fn()
  await readEvents(
    fragmented(`${started}: alive\n\n${done}`),
    notify,
    new AbortController().signal
  )
  expect(notify).toHaveBeenCalledTimes(2)
  expect(notify).toHaveBeenNthCalledWith(
    1,
    expect.objectContaining({ event: 'started', model: '模型' })
  )
})
it.each([
  started,
  done,
  started + done.replace('"seq":2', '"seq":1'),
  started + done.replace('"quota":0', '"quota":-1'),
  started + done.slice(0, -1),
])('rejects missing, malformed or reordered frames %#', async (input) => {
  await expect(
    readEvents(fragmented(input), vi.fn(), new AbortController().signal)
  ).rejects.toThrow()
})
