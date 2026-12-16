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
/** The keypress lands in a field that is typing something of its own. */
export function keyLandsInTextField(event: KeyboardEvent) {
  const target = event.target
  if (!(target instanceof HTMLElement)) return false
  return (
    target.closest(
      'input, textarea, select, [contenteditable]:not([contenteditable="false"])'
    ) !== null
  )
}

/**
 * The panels that take the whole page while they are up. The dialog and the
 * sheet are the same Base UI popup in two shapes, so a query for the dialog
 * alone leaves the model-details sheet out; the drawer and the confirmation
 * dialog are modal too.
 *
 * A `[role="dialog"]` query would also match the popovers: Base UI gives any
 * popup that role, and a popover is not modal, so it must not swallow a
 * page-wide shortcut.
 */
const MODAL_PANEL_SELECTOR = [
  '[data-slot="dialog-content"]',
  '[data-slot="alert-dialog-content"]',
  '[data-slot="sheet-content"]',
  '[data-slot="drawer-content"]',
].join(',')

/** A panel that owns the page is up, so a shortcut must not reach past it. */
export function isModalPanelOpen() {
  return document.querySelector(MODAL_PANEL_SELECTOR) !== null
}
