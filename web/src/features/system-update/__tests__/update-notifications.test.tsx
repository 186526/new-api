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
import { focusManager, onlineManager } from '@tanstack/react-query'
import { act, render, renderHook, waitFor } from '@testing-library/react'
import { describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { useSystemUpdatePreferencesStore, useSystemUpdateStore } from '../store'
import { SystemUpdateAction } from '../system-update-action'
import { SYSTEM_UPDATE_INTERVAL, useSystemUpdate } from '../use-system-update'
import {
  release,
  fetchMock,
  client,
  respondWithRelease,
  resetUpdateClient,
  updateWrapper,
} from './update-checking-fixture'

describe('version notification preferences', () => {
  test('keeps the ignored release after reload even when the update cache is cleared', async () => {
    const first = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await waitFor(() => expect(first.result.current.shouldNotify).toBe(true))
    act(() => first.result.current.setIgnored(true))
    expect(first.result.current.hasUpdate).toBe(true)
    expect(first.result.current.shouldNotify).toBe(false)
    const saved = localStorage.getItem('system-update-preferences:v1')
    expect(saved).not.toBeNull()
    first.unmount()
    client.clear()
    useSystemUpdateStore.setState({ snapshot: null })
    useSystemUpdateStore.persist.clearStorage()
    useSystemUpdatePreferencesStore.setState({ ignoredVersionsByUserId: {} })
    localStorage.setItem('system-update-preferences:v1', String(saved))
    await useSystemUpdatePreferencesStore.persist.rehydrate()
    resetUpdateClient()
    const second = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await waitFor(() => expect(second.result.current.hasUpdate).toBe(true))
    expect(second.result.current.isIgnored).toBe(true)
    expect(second.result.current.shouldNotify).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  test('keeps preferences across logout and isolates ignore and restore actions by administrator', async () => {
    const hook = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await waitFor(() => expect(hook.result.current.shouldNotify).toBe(true))
    act(() => hook.result.current.setIgnored(true))
    act(() => useAuthStore.getState().auth.reset())
    expect(hook.result.current.shouldNotify).toBe(false)
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 2, username: 'other-admin', role: ROLE.ADMIN })
    )
    expect(hook.result.current.shouldNotify).toBe(true)
    act(() => hook.result.current.setIgnored(true))
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 1, username: 'admin', role: ROLE.ADMIN })
    )
    expect(hook.result.current.isIgnored).toBe(true)
    act(() => hook.result.current.setIgnored(false))
    expect(hook.result.current.shouldNotify).toBe(true)
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 2, username: 'other-admin', role: ROLE.ADMIN })
    )
    expect(hook.result.current.isIgnored).toBe(true)
    expect(hook.result.current.shouldNotify).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test('retains ignored tags after manual checks and failures while notifying for a different release', async () => {
    const hook = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await waitFor(() => expect(hook.result.current.shouldNotify).toBe(true))
    act(() => hook.result.current.setIgnored(true))
    await act(async () => hook.result.current.checkNow())
    expect(hook.result.current.isIgnored).toBe(true)
    expect(hook.result.current.shouldNotify).toBe(false)
    fetchMock.mockImplementation(async () => new Response('', { status: 429 }))
    await act(async () => hook.result.current.checkNow())
    await waitFor(() =>
      expect(hook.result.current.snapshot?.error).toBe('rate-limit')
    )
    expect(hook.result.current.release?.tag_name).toBe(release.tag_name)
    expect(hook.result.current.isIgnored).toBe(true)
    expect(hook.result.current.shouldNotify).toBe(false)
    respondWithRelease('v1.0.0-rc.37')
    await act(async () => hook.result.current.checkNow())
    await waitFor(() =>
      expect(hook.result.current.release?.tag_name).toBe('v1.0.0-rc.37')
    )
    expect(hook.result.current.shouldNotify).toBe(true)
    expect(hook.result.current.isIgnored).toBe(false)
    respondWithRelease()
    await act(async () => hook.result.current.checkNow())
    await waitFor(() =>
      expect(hook.result.current.release?.tag_name).toBe(release.tag_name)
    )
    expect(hook.result.current.isIgnored).toBe(true)
    expect(hook.result.current.shouldNotify).toBe(false)
  })

  test('updates every entry when another tab ignores a version or clears preferences', async () => {
    const first = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    const second = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await waitFor(() => expect(first.result.current.shouldNotify).toBe(true))
    const saved = JSON.stringify({
      state: { ignoredVersionsByUserId: { 1: [release.tag_name] } },
      version: 0,
    })
    act(() => {
      localStorage.setItem('system-update-preferences:v1', saved)
      window.dispatchEvent(
        new StorageEvent('storage', {
          key: 'system-update-preferences:v1',
          newValue: saved,
        })
      )
    })
    expect(first.result.current.shouldNotify).toBe(false)
    expect(second.result.current.shouldNotify).toBe(false)
    act(() => {
      localStorage.removeItem('system-update-preferences:v1')
      window.dispatchEvent(
        new StorageEvent('storage', {
          key: 'system-update-preferences:v1',
          newValue: null,
        })
      )
    })
    expect(first.result.current.shouldNotify).toBe(true)
    expect(second.result.current.shouldNotify).toBe(true)
    act(() => first.result.current.setIgnored(true))
    act(() => {
      localStorage.clear()
      window.dispatchEvent(new StorageEvent('storage', { key: null }))
    })
    expect(first.result.current.shouldNotify).toBe(true)
    expect(second.result.current.shouldNotify).toBe(true)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test.each(['corrupt', 'invalid', 'blocked'])(
    'keeps ignore and restore usable when preference storage is %s',
    async (state) => {
      if (state === 'blocked') {
        vi.spyOn(localStorage, 'getItem').mockImplementation(() => {
          throw new Error('storage blocked')
        })
        vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
          throw new Error('storage blocked')
        })
      } else {
        localStorage.setItem(
          'system-update-preferences:v1',
          state === 'corrupt'
            ? '{bad json'
            : JSON.stringify({
                state: { ignoredVersionsByUserId: { 1: release.tag_name } },
                version: 0,
              })
        )
      }
      const hook = renderHook(useSystemUpdate, { wrapper: updateWrapper })
      await waitFor(() => expect(hook.result.current.shouldNotify).toBe(true))
      act(() => hook.result.current.setIgnored(true))
      expect(hook.result.current.shouldNotify).toBe(false)
      act(() => hook.result.current.setIgnored(false))
      expect(hook.result.current.shouldNotify).toBe(true)
    }
  )
})

describe('update cache and scheduling', () => {
  test('refreshes the server version during a later automatic check and clears an installed update', async () => {
    vi.useFakeTimers()
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify([release]))
    )
    const hook = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(hook.result.current.hasUpdate).toBe(true)
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: { version: release.tag_name } },
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL + 1)
    })
    expect(hook.result.current.currentVersion).toBe(release.tag_name)
    expect(hook.result.current.hasUpdate).toBe(false)
  })

  test('restores a successful result from storage without requesting it again on reload', async () => {
    const first = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await waitFor(() => expect(first.result.current.hasUpdate).toBe(true))
    first.unmount()
    client.clear()
    const saved = localStorage.getItem('system-update:v1')
    expect(saved).not.toBeNull()
    useSystemUpdateStore.setState({ snapshot: null })
    localStorage.setItem('system-update:v1', String(saved))
    await useSystemUpdateStore.persist.rehydrate()
    resetUpdateClient()
    const second = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    expect(second.result.current.hasUpdate).toBe(true)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test.each(['corrupt', 'blocked', 'future'])(
    'keeps checking when persisted storage is %s',
    async (state) => {
      if (state === 'corrupt') {
        localStorage.setItem('system-update:v1', '{bad json')
        await useSystemUpdateStore.persist.rehydrate()
      } else if (state === 'future') {
        localStorage.setItem(
          'system-update:v1',
          JSON.stringify({
            state: {
              snapshot: {
                release,
                lastCheckedAt: 0,
                lastAttemptAt: Date.now() + 86_400_000,
                error: null,
              },
            },
            version: 0,
          })
        )
        await useSystemUpdateStore.persist.rehydrate()
      } else {
        vi.spyOn(localStorage, 'getItem').mockImplementation(() => {
          throw new Error('storage blocked')
        })
        vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
          throw new Error('storage blocked')
        })
      }
      const hook = renderHook(useSystemUpdate, { wrapper: updateWrapper })
      await waitFor(() => expect(hook.result.current.hasUpdate).toBe(true))
      expect(fetchMock).toHaveBeenCalledTimes(1)
    }
  )

  test('waits one hour across multiple consumers and stops polling after logout', async () => {
    vi.useFakeTimers()
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify([release]))
    )
    const first = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(first.result.current.hasUpdate).toBe(true)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL / 2)
    })
    renderHook(useSystemUpdate, { wrapper: updateWrapper })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL / 2)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL / 2)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    act(() => useAuthStore.getState().auth.reset())
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  test('waits while hidden or offline and checks stale results after visibility or connectivity returns', async () => {
    vi.useFakeTimers()
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify([release]))
    )
    focusManager.setFocused(false)
    renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).not.toHaveBeenCalled()

    await act(async () => {
      focusManager.setFocused(true)
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    act(() => focusManager.setFocused(false))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL)
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await act(async () => {
      focusManager.setFocused(true)
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)

    act(() => onlineManager.setOnline(false))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await act(async () => {
      onlineManager.setOnline(true)
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  test('aborts an in-flight request when the administrator logs out', async () => {
    let requestSignal: AbortSignal | null | undefined
    fetchMock.mockImplementation((_url, init) => {
      requestSignal = init?.signal
      return new Promise((_resolve, reject) => {
        requestSignal?.addEventListener('abort', () =>
          reject(new DOMException('Aborted', 'AbortError'))
        )
      })
    })
    const view = render(<SystemUpdateAction />, { wrapper: updateWrapper })
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
    act(() => useAuthStore.getState().auth.reset())
    expect(view.queryByRole('button')).not.toBeInTheDocument()
    await waitFor(() => expect(requestSignal?.aborted).toBe(true))
    expect(useSystemUpdateStore.getState().snapshot).toBeNull()
  })

  test('times out after ten seconds without an immediate retry on focus or remount', async () => {
    vi.useFakeTimers()
    fetchMock.mockImplementation(
      (_url, init) =>
        new Promise((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () =>
            reject(new DOMException('Aborted', 'AbortError'))
          )
        })
    )
    const hook = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_001)
    })
    expect(hook.result.current.snapshot?.error).toBe('timeout')
    expect(hook.result.current.checking).toBe(false)
    hook.unmount()
    renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await act(async () => {
      focusManager.setFocused(false)
      await vi.advanceTimersByTimeAsync(1)
      focusManager.setFocused(true)
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test.each([
    [403, '[]', 'rate-limit'],
    [500, '[]', 'network'],
    [200, '{}', 'payload'],
    [200, '[{"tag_name":42}]', 'payload'],
    [200, 'not JSON', 'payload'],
  ])('records HTTP %s with body %s as %s', async (status, body, error) => {
    fetchMock.mockResolvedValue(new Response(body, { status }))
    const hook = renderHook(useSystemUpdate, { wrapper: updateWrapper })
    await waitFor(() => expect(hook.result.current.snapshot?.error).toBe(error))
    expect(hook.result.current.hasUpdate).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })
})
