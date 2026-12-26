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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { wechatLoginByCode } from '../../api'
import { OAuthProviders } from '../oauth-providers'

const handleLoginResult = vi.hoisted(() => vi.fn())
vi.mock('../../api', () => ({ wechatLoginByCode: vi.fn() }))
vi.mock('../../hooks/use-auth-redirect', () => ({
  useAuthRedirect: () => ({ handleLoginResult }),
}))

afterEach(() => vi.resetAllMocks())

test('WeChat respects consent, then forwards the code and sign-in destination', async () => {
  const status = {
    wechat_login: true,
    data: { WeChatAccountQRCodeImageURL: '/code.png' },
  }
  const { rerender } = render(<OAuthProviders status={status} disabled />)
  const login = screen.getByRole('button', { name: 'Continue with WeChat' })
  expect(login).toBeDisabled()
  rerender(<OAuthProviders status={status} redirectTo='/dashboard' />)
  fireEvent.click(login)
  expect(
    await screen.findByRole('img', { name: 'WeChat login QR code' })
  ).toHaveAttribute('src', '/code.png')
  const confirm = screen.getByRole('button', { name: 'Confirm' })
  expect(confirm).toBeDisabled()
  fireEvent.change(screen.getByLabelText('Verification code'), {
    target: { value: '1234' },
  })
  vi.mocked(wechatLoginByCode).mockResolvedValue({
    success: true,
    message: '',
    data: { challenge: true },
  })
  fireEvent.click(confirm)
  await waitFor(() =>
    expect(handleLoginResult).toHaveBeenCalledWith(
      { challenge: true },
      '/dashboard'
    )
  )
  expect(wechatLoginByCode).toHaveBeenCalledWith('1234')
})

test('cancel clears a WeChat verification code when no QR image is configured', async () => {
  render(<OAuthProviders status={{ wechat_login: true }} />)
  const login = screen.getByRole('button', { name: 'Continue with WeChat' })
  fireEvent.click(login)
  expect(
    await screen.findByText(
      'QR code is not configured. Please contact support.'
    )
  ).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Verification code'), {
    target: { value: '1234' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  fireEvent.click(login)
  expect(await screen.findByLabelText('Verification code')).toHaveValue('')
})
