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
/** The image parts a document refers to, and whether each has a file. */
import { isJsonObject, textOrNull, type SystemOneJsonObject } from './json'
import type { SystemOneVisualAsset } from './model'
import { problem, type SystemOneProblem } from './problem'
import { validateSystemOneDocument } from './validate-document'

/** The image parts a document asks for, each mapped to the asset naming it. */
function referencedAssetParts(
  document: SystemOneJsonObject
): Map<string, string> {
  const referenced = new Map<string, string>()
  if (!isJsonObject(document.assets)) return referenced
  for (const [name, raw] of Object.entries(document.assets)) {
    if (!isJsonObject(raw)) continue
    const part = textOrNull(raw.part)
    if (part) referenced.set(part, name)
  }
  return referenced
}

/**
 * The files a multipart body carries beside its document, in document order.
 * A part the document does not name is left out, since the relay rejects a
 * part nothing refers to.
 */
export function documentParts(
  document: SystemOneJsonObject,
  assets: SystemOneVisualAsset[]
): { part: string; file: File }[] {
  const held = new Map(
    assets.flatMap((asset) =>
      asset.file ? [[asset.part, asset.file] as const] : []
    )
  )
  return [...referencedAssetParts(document).keys()].flatMap((part) => {
    const file = held.get(part)
    return file ? [{ part, file }] : []
  })
}

/**
 * Checks a document as `relay/systemone_validate.go` and
 * `relaykit/systemone/multipart.go` do, so the builder reports a field before
 * the request is sent. The relay still validates what it receives; this is the
 * same rules read a second time.
 *
 * `visual` supplies the attached files: an asset naming a part no file carries
 * cannot be sent, because the multipart body would lack the image it refers to.
 */
export function systemOneProblems(
  document: SystemOneJsonObject,
  visual: SystemOneVisualAsset[],
  options: { longContext: boolean; imagesEnabled: boolean }
): SystemOneProblem[] {
  const held = new Set(
    visual.flatMap((asset) => (asset.file ? [asset.part] : []))
  )
  const missingFiles = [...referencedAssetParts(document)]
    .filter(([part]) => !held.has(part))
    .map(([, name]) =>
      problem(['assets', name], 'Attach an image for this asset.', 'missing')
    )
  return [...missingFiles, ...validateSystemOneDocument(document, options)]
}
