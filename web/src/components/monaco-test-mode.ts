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

// jsdom has no layout engine, so Monaco cannot measure an editor in Vitest.
// The facade keeps component tests on the public value and event contract.
// Keeping this check in its own module leaves Monaco out of the test graph.
export function isMonacoFacadeEnabled(): boolean {
  const testMode: string = import.meta.env.MODE
  return import.meta.env.VITEST === 'true' || testMode === 'test'
}
