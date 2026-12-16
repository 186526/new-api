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
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import { Sheet, SheetContent, SheetTitle } from '@/components/ui/sheet'

import { isModalPanelOpen } from '../keyboard'

describe('isModalPanelOpen', () => {
  it('reports no panel on a bare page', () => {
    render(<p>Pricing</p>)

    expect(isModalPanelOpen()).toBe(false)
  })

  it('reports a dialog as a panel that owns the page', async () => {
    render(
      <Dialog open onOpenChange={() => undefined}>
        <DialogContent>
          <DialogTitle>Sign in to continue</DialogTitle>
        </DialogContent>
      </Dialog>
    )
    await screen.findByRole('dialog', { name: 'Sign in to continue' })

    expect(isModalPanelOpen()).toBe(true)
  })

  it('reports a sheet as a panel, even though its marker is not the dialog one', async () => {
    render(
      <Sheet open onOpenChange={() => undefined}>
        <SheetContent>
          <SheetTitle>Model details</SheetTitle>
        </SheetContent>
      </Sheet>
    )
    const sheet = await screen.findByRole('dialog', { name: 'Model details' })
    expect(sheet).toHaveAttribute('data-slot', 'sheet-content')

    expect(isModalPanelOpen()).toBe(true)
  })

  it('reports a confirmation dialog as a panel', async () => {
    render(
      <AlertDialog open>
        <AlertDialogContent>
          <AlertDialogTitle>Delete this key?</AlertDialogTitle>
        </AlertDialogContent>
      </AlertDialog>
    )
    // A confirmation dialog carries `role="alertdialog"`, and it owns the page
    // just as a dialog does.
    await screen.findByRole('alertdialog', { name: 'Delete this key?' })

    expect(isModalPanelOpen()).toBe(true)
  })

  it('leaves a popover out, since a popover does not own the page', async () => {
    render(
      <Popover open>
        <PopoverTrigger render={<Button>Details</Button>} />
        <PopoverContent>
          <PopoverTitle>Quota note</PopoverTitle>
        </PopoverContent>
      </Popover>
    )
    // Base UI gives the popover role="dialog" too, so the role alone would
    // mistake every open popover for a modal panel.
    const popover = await screen.findByRole('dialog', { name: 'Quota note' })
    expect(popover).toHaveAttribute('data-slot', 'popover-content')

    expect(isModalPanelOpen()).toBe(false)
  })

  it('reports no panel again once the sheet closes', async () => {
    const { rerender } = render(
      <Sheet open onOpenChange={() => undefined}>
        <SheetContent>
          <SheetTitle>Model details</SheetTitle>
        </SheetContent>
      </Sheet>
    )
    await screen.findByRole('dialog', { name: 'Model details' })

    rerender(
      <Sheet open={false} onOpenChange={() => undefined}>
        <SheetContent>
          <SheetTitle>Model details</SheetTitle>
        </SheetContent>
      </Sheet>
    )

    // A closed panel unmounts, so it must not keep swallowing the shortcut.
    expect(isModalPanelOpen()).toBe(false)
  })
})
