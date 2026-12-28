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
import { useEffect, useState } from 'react'

import {
  visualToDocument,
  type SystemOneJsonObject,
  type SystemOneVisualModel,
} from '../lib/systemone-schema'

export function formatDocument(model: SystemOneVisualModel): string {
  return JSON.stringify(visualToDocument(model), null, 2)
}

export function filesByPart(model: SystemOneVisualModel): Map<string, File> {
  return new Map(
    model.assets.flatMap((asset) =>
      asset.file ? [[asset.part, asset.file] as const] : []
    )
  )
}

/** The request a response answers: its document and the images it carried. */
export type SystemOneSubmission = {
  document: SystemOneJsonObject
  parts: { part: string; file: File }[]
}

export type SystemOneRun = {
  status: number
  ok: boolean
  body: unknown
  rawText: string
  durationMs: number
  submission: SystemOneSubmission
}

export const NO_PARTS: { part: string; file: File }[] = []

const NO_URLS: Map<string, string> = new Map()

type PartUrlBatch = {
  parts: { part: string; file: File }[]
  urls: Map<string, string>
}

/** A URL per submitted image part, created and revoked in one effect. */
export function usePartUrls(
  parts: { part: string; file: File }[]
): Map<string, string> {
  const [batch, setBatch] = useState<PartUrlBatch>(() => ({
    parts: NO_PARTS,
    urls: NO_URLS,
  }))
  useEffect(() => {
    const urls = new Map<string, string>()
    try {
      for (const entry of parts) {
        urls.set(entry.part, URL.createObjectURL(entry.file))
      }
    } catch {
      for (const url of urls.values()) URL.revokeObjectURL(url)
      setBatch({ parts, urls: NO_URLS })
      return
    }
    setBatch({ parts, urls })
    return () => {
      for (const url of urls.values()) URL.revokeObjectURL(url)
    }
  }, [parts])
  // A batch is only ever read against the parts it was made for, so a new
  // submission never draws on the previous submission's URLs.
  return batch.parts === parts ? batch.urls : NO_URLS
}
