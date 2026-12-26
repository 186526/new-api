// @vitest-environment jsdom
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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api, getFreshAuthHeaders } from '@/lib/api'

import { playgroundSearchSchema } from '../../lib/search-schema'
import { playgroundToolPath } from '../../lib/tools-request'
import { PlaygroundTools } from '../playground-tools'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) =>
      options
        ? key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
            String(options[name] ?? '')
          )
        : key,
  }),
}))

// The dashboard session is the only credential these routes accept, so the
// helper is mocked rather than left to read an empty auth store.
vi.mock('@/lib/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/api')>()),
  getFreshAuthHeaders: vi.fn(),
}))

const request = vi.fn<typeof fetch>()

beforeEach(() => {
  // The group picker asks only for the caller's own groups.
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: { trial: { desc: '', ratio: 1 }, standard: { desc: '', ratio: 1 } },
    },
  })
  // Decision 1A: the playground holds no key, so nothing is listed or fetched.
  vi.spyOn(api, 'post')
  // A vi.mock factory survives `restoreAllMocks`, so it is set per test.
  vi.mocked(getFreshAuthHeaders).mockResolvedValue({
    'Content-Type': 'application/json',
    Authorization: 'Bearer session-token',
  })
  vi.stubGlobal('fetch', request)
})

afterEach(() => {
  cleanup()
  request.mockReset()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function show(search = '?mode=tools') {
  const options = playgroundSearchSchema.parse(
    Object.fromEntries(new URLSearchParams(search))
  )
  const client = new QueryClient({ defaultOptions: { queries: { gcTime: 0 } } })
  render(
    <QueryClientProvider client={client}>
      <PlaygroundTools
        userId={7}
        endpoint={options.endpoint ?? 'moonshot/search'}
        group={options.group ?? ''}
        model={options.model}
      />
    </QueryClientProvider>
  )
}

function answer(body: string, mediaType = 'application/json', status = 200) {
  request.mockResolvedValue(
    new Response(body, {
      status,
      headers: { 'Content-Type': mediaType },
    })
  )
}

async function send(prompt: string, field = 'Search query') {
  fireEvent.change(screen.getByLabelText(field), { target: { value: prompt } })
  fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  await screen.findByLabelText('HTTP 200')
}

describe('playgroundToolPath', () => {
  it.each([
    ['tools/search', '/pg/tools/search'],
    ['tools/fetch', '/pg/tools/fetch'],
    ['alpha/search', '/pg/alpha/search'],
    ['moonshot/search', '/pg/moonshot.service/v1/search'],
    ['moonshot/fetch', '/pg/moonshot.service/v1/fetch'],
  ] as const)('maps %s onto %s', (endpoint, path) => {
    expect(playgroundToolPath(endpoint)).toBe(path)
  })
})

describe('Tools workbench', () => {
  it('sends a page summary without range controls and only for tools/fetch', async () => {
    show('?mode=tools&endpoint=tools/fetch')
    fireEvent.change(screen.getByLabelText('Offset'), {
      target: { value: '12' },
    })
    fireEvent.change(screen.getByLabelText('Max chars'), {
      target: { value: '55' },
    })
    fireEvent.click(screen.getByLabelText('Summarize page'))
    expect(screen.getByLabelText('Offset')).toBeDisabled()
    expect(screen.getByLabelText('Max chars')).toBeDisabled()
    answer('{"content":"Short answer","summary":"generated"}')
    await send('https://example.test/', 'URL')
    expect(request.mock.calls[0][1]?.body).toBe(
      JSON.stringify({ url: 'https://example.test/', summary: true })
    )
    fireEvent.click(screen.getByRole('tab', { name: 'cURL' }))
    expect(await screen.findByText(/"summary": true/)).toBeVisible()
    fireEvent.change(screen.getByLabelText('Endpoint'), {
      target: { value: 'moonshot/fetch' },
    })
    expect(screen.queryByLabelText('Summarize page')).toBeNull()
    expect(screen.queryByText(/"summary": true/)).toBeNull()
  })
  it.each([
    ['trial', 'Billed to the trial group and may incur charges.'],
    ['', 'Billed to your user group and may incur charges.'],
  ])(
    'bills the request to the console group %s, not to a saved channel',
    (group, copy) => {
      show(`?mode=tools&endpoint=tools/search${group ? `&group=${group}` : ''}`)

      expect(screen.getByText(copy, { exact: false })).toBeTruthy()
      expect(screen.queryByText(/saved channel/)).toBeNull()
    }
  )

  it.each([
    {
      endpoint: 'tools/search',
      input: ' example query ',
      payload: { query: 'example query' },
      body: '{"results":[]}',
    },
    {
      endpoint: 'tools/fetch',
      input: 'https://example.test/',
      payload: { url: 'https://example.test/' },
      body: '{"title":"Example","content":"page body"}',
    },
    {
      endpoint: 'alpha/search',
      input: 'example query',
      payload: {
        model: 'example-model',
        commands: { search_query: [{ q: 'example query' }] },
      },
      body: '{"results":[]}',
    },
    {
      endpoint: 'moonshot/search',
      input: 'example query',
      payload: { text_query: 'example query' },
      body: '{"search_results":[]}',
    },
    {
      endpoint: 'moonshot/fetch',
      input: 'https://example.test/',
      payload: { url: 'https://example.test/' },
      body: '# Example page',
      mediaType: 'text/markdown; charset=utf-8',
    },
  ])(
    'sends $endpoint through the console session with the group header',
    async ({ endpoint, input, payload, body, mediaType }) => {
      show(`?mode=tools&endpoint=${encodeURIComponent(endpoint)}&group=trial`)
      const field = 'url' in payload ? 'URL' : 'Search query'
      const prompt = 'model' in payload ? undefined : input
      if ('model' in payload) {
        fireEvent.change(screen.getByLabelText('Model'), {
          target: { value: payload.model },
        })
      }
      answer(body, mediaType)
      await send(prompt ?? input, field)

      expect(request).toHaveBeenCalledExactlyOnceWith(
        playgroundToolPath(endpoint as never),
        expect.objectContaining({
          method: 'POST',
          credentials: 'same-origin',
          headers: {
            'Content-Type': 'application/json',
            Authorization: 'Bearer session-token',
            'X-Playground-Group': 'trial',
          },
          body: JSON.stringify(payload),
        })
      )
      // Decision 1A: no key is listed, fetched, or sent.
      expect(api.post).not.toHaveBeenCalled()
    }
  )

  it('omits the group header when the caller leaves the group to the server', async () => {
    show('?mode=tools&endpoint=moonshot/search')
    answer('{"search_results":[]}')
    await send('example query')

    const [, init] = request.mock.calls[0]
    expect(init?.headers).toEqual({
      'Content-Type': 'application/json',
      Authorization: 'Bearer session-token',
    })
  })

  it('never puts the group inside the JSON body', async () => {
    show('?mode=tools&endpoint=tools/search&group=trial')
    answer('{"results":[]}')
    await send('example query')

    const [, init] = request.mock.calls[0]
    expect(JSON.parse(String(init?.body))).toEqual({ query: 'example query' })
    expect(init?.headers).toMatchObject({
      Authorization: 'Bearer session-token',
      'X-Playground-Group': 'trial',
    })
  })

  it('renders search hits as linked source cards with their snippets', async () => {
    show('?mode=tools&endpoint=tools/search&group=trial')
    answer(
      JSON.stringify({
        results: [
          {
            title: 'First source',
            url: 'https://example.test/first',
            snippet: 'The first snippet',
          },
          { title: 'Second source', url: 'https://example.test/second' },
        ],
      })
    )
    await send('example query')

    const first = await screen.findByRole('link', { name: 'First source' })
    expect(first.getAttribute('href')).toBe('https://example.test/first')
    expect(first.getAttribute('target')).toBe('_blank')
    expect(screen.getByText('The first snippet')).toBeTruthy()
    expect(
      screen.getByRole('link', { name: 'Second source' }).getAttribute('href')
    ).toBe('https://example.test/second')
  })

  it('renders a Moonshot search answer from its own results member', async () => {
    show('?mode=tools&endpoint=moonshot/search&group=trial')
    answer(
      JSON.stringify({
        search_results: [
          {
            title: 'Moonshot hit',
            url: 'https://example.test/moonshot',
            snippet: 'A snippet',
          },
        ],
      })
    )
    await send('example query')

    expect(
      (await screen.findByRole('link', { name: 'Moonshot hit' })).getAttribute(
        'href'
      )
    ).toBe('https://example.test/moonshot')
  })

  it('says so when a search answers with no hits', async () => {
    show('?mode=tools&endpoint=tools/search&group=trial')
    answer('{"results":[]}')
    await send('example query')

    expect(await screen.findByText('No results')).toBeTruthy()
  })

  it('renders a fetched page title and its body preview', async () => {
    show('?mode=tools&endpoint=tools/fetch&group=trial')
    answer(
      JSON.stringify({ title: 'Fetched page', content: 'The extracted body' })
    )
    await send('https://example.test/', 'URL')

    const page = await screen.findByRole('article', { name: 'Page' })
    expect(
      within(page).getByRole('heading', { name: 'Fetched page' })
    ).toBeTruthy()
    expect(within(page).getByText('The extracted body')).toBeTruthy()
  })

  it('reads on from a truncated page without changing the URL', async () => {
    show('?mode=tools&endpoint=tools/fetch&group=trial')
    answer(
      JSON.stringify({
        title: 'Long page',
        content: [
          'The first range.',
          '',
          '[TRUNCATED: showing chars 0..24000 of 128450 (18%). Remaining: 104450 chars.]',
          '',
          'Next: call web_fetch again with the same url and offset=24000 to read the rest of the page.',
        ].join('\n'),
      })
    )
    await send('https://example.test/long', 'URL')
    request.mockReset()
    answer(JSON.stringify({ title: 'Long page', content: 'The second range.' }))

    fireEvent.click(
      await screen.findByRole('button', { name: 'Continue reading' })
    )
    await screen.findByLabelText('HTTP 200')

    expect(request).toHaveBeenCalledExactlyOnceWith(
      playgroundToolPath('tools/fetch'),
      expect.objectContaining({
        body: JSON.stringify({
          url: 'https://example.test/long',
          offset: 24000,
          max_chars: 24000,
        }),
      })
    )
    // The URL field keeps the address the caller typed; the range is a body
    // member, not part of the address.
    expect((screen.getByLabelText('URL') as HTMLInputElement).value).toBe(
      'https://example.test/long'
    )
  })

  it('reads one declaration of a source file by its outline range', async () => {
    show('?mode=tools&endpoint=tools/fetch&group=trial')
    answer(
      JSON.stringify({
        title: 'main.go',
        content: [
          'package main',
          '',
          'Code outline (go, 42 lines, 1200 chars). line marks where a declaration starts; read one with offset and max_chars.',
          '- type Config | line=3 offset=0 len=180',
          '- func main | line=40 offset=1180 len=20',
        ].join('\n'),
      })
    )
    await send('https://example.test/main.go', 'URL')
    request.mockReset()
    answer(JSON.stringify({ title: 'main.go', content: 'func main() {}' }))

    fireEvent.click(await screen.findByRole('button', { name: /Config/ }))
    await screen.findByLabelText('HTTP 200')

    expect(request).toHaveBeenCalledExactlyOnceWith(
      playgroundToolPath('tools/fetch'),
      expect.objectContaining({
        body: JSON.stringify({
          url: 'https://example.test/main.go',
          offset: 0,
          max_chars: 180,
        }),
      })
    )
  })

  it('renders a Moonshot fetched page as markdown', async () => {
    show('?mode=tools&endpoint=moonshot/fetch&group=trial')
    answer('# Example page\n\nBody text', 'text/markdown; charset=utf-8')
    await send('https://example.test/', 'URL')

    const page = await screen.findByRole('article', { name: 'Page' })
    expect(
      within(page).getByRole('heading', { name: 'Example page' })
    ).toBeTruthy()
    expect(within(page).getByText('Body text')).toBeTruthy()
  })

  it('rejects a non-HTTP fetch URL before any request leaves the browser', async () => {
    show('?mode=tools&endpoint=tools/fetch&group=trial')
    fireEvent.change(screen.getByLabelText('URL'), {
      target: { value: 'ftp://example.test/' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))

    await waitFor(() =>
      expect(screen.getByLabelText('URL').getAttribute('aria-invalid')).toBe(
        'true'
      )
    )
    expect(
      screen.getByText('Enter an HTTP or HTTPS URL without credentials.')
    ).toBeTruthy()
    expect(request).not.toHaveBeenCalled()
  })

  it.each([
    'example.test/',
    'http://user:secret@example.test/',
    'javascript:alert(1)',
  ])('rejects the fetch URL %s', async (url) => {
    show('?mode=tools&endpoint=tools/fetch&group=trial')
    fireEvent.change(screen.getByLabelText('URL'), { target: { value: url } })
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))

    await waitFor(() =>
      expect(screen.getByLabelText('URL').getAttribute('aria-invalid')).toBe(
        'true'
      )
    )
    expect(request).not.toHaveBeenCalled()
  })

  it('requires an Alpha Search model before sending', async () => {
    show('?mode=tools&endpoint=alpha/search&group=trial')
    fireEvent.change(screen.getByLabelText('Search query'), {
      target: { value: 'example query' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))

    expect(await screen.findByText('Enter an Alpha Search model.')).toBeTruthy()
    expect(request).not.toHaveBeenCalled()
  })

  it('exports a curl command on the absolute public URL with a placeholder key', async () => {
    show('?mode=tools&endpoint=tools/search&group=trial')
    fireEvent.change(screen.getByLabelText('Search query'), {
      target: { value: 'example query' },
    })
    fireEvent.click(screen.getByRole('tab', { name: 'cURL' }))

    // The command names this site's origin, so a copied command runs outside
    // the tab. It calls `/v1` with a key, not `/pg` with the console session:
    // `X-Playground-Group` is read only under `/pg`, so naming a group here
    // would produce a command whose header the server ignores.
    const command = await screen.findByText(/curl /)
    const text = command.textContent ?? ''
    expect(
      text.startsWith(`curl ${window.location.origin}/v1/tools/search`)
    ).toBe(true)
    expect(text).toContain('-H "Authorization: Bearer $NEW_API_KEY"')
    expect(text).toContain('"query": "example query"')
    expect(text).not.toContain('sk-')
    expect(text).not.toContain('X-Playground-Group')
  })

  it('shows how long the answered request took', async () => {
    // Every `performance.now()` call advances the clock by 12ms, so the two the
    // request brackets itself with measure exactly 12ms.
    let clock = 0
    vi.spyOn(performance, 'now').mockImplementation(() => {
      clock += 12
      return clock
    })
    show('?mode=tools&endpoint=moonshot/search&group=trial')
    answer('{"search_results":[]}')
    await send('example query')

    expect(screen.getByLabelText('HTTP 200')).toHaveTextContent('200')
    // `ResponseViewer` renders the duration only when the answer carries one.
    expect(screen.getByText('12ms')).toBeTruthy()
  })

  it('marks a failed request without retrying it', async () => {
    show('?mode=tools&endpoint=moonshot/search&group=trial')
    answer(
      JSON.stringify({
        error: { code: 'websearch_group_disabled', message: 'Denied' },
      }),
      'application/json',
      403
    )
    fireEvent.change(screen.getByLabelText('Search query'), {
      target: { value: 'example query' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))

    await waitFor(() => expect(screen.getByLabelText('HTTP 403')).toBeTruthy())
    expect(screen.getAllByText('Request failed').length).toBeGreaterThan(0)
    expect(request).toHaveBeenCalledTimes(1)
  })

  it('shows why a request could not be sent instead of naming a key', async () => {
    // A lapsed dashboard session is the likeliest reason a send never leaves
    // the browser, and `getFreshAuthHeaders` already words it.
    vi.mocked(getFreshAuthHeaders).mockRejectedValue(
      new Error('Session expired!')
    )
    show('?mode=tools&endpoint=moonshot/search&group=trial')
    fireEvent.change(screen.getByLabelText('Search query'), {
      target: { value: 'example query' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Send request' }))

    expect(await screen.findByText('Session expired!')).toBeTruthy()
    // This panel has no API key field, so it must not ask for one.
    expect(screen.queryByText(/API key/i)).toBeNull()
    expect(request).not.toHaveBeenCalled()
  })

  it('shows the empty state and endpoint examples before a request runs', () => {
    show('?mode=tools&group=trial')

    expect(
      screen.getByText('Run a request to see its answer here.')
    ).toBeTruthy()
    expect(
      screen.getByRole('button', { name: '/v1/tools/search' })
    ).toBeTruthy()
    expect(request).not.toHaveBeenCalled()
  })

  it('ignores a custom request target and falls back to Moonshot Search', () => {
    show('?mode=tools&endpoint=https://example.test&model=example-model')

    expect((screen.getByLabelText('Endpoint') as HTMLSelectElement).value).toBe(
      'moonshot/search'
    )
    expect(screen.queryByLabelText('Model')).toBeNull()
  })

  it.each(['%20%20', 'x'.repeat(256)])(
    'leaves the model field empty for an invalid Alpha suggestion (%s)',
    async (model) => {
      show(`?mode=tools&endpoint=alpha/search&model=${model}`)

      expect((screen.getByLabelText('Model') as HTMLInputElement).value).toBe(
        ''
      )
    }
  )
})
