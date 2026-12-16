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
import { useTranslation } from 'react-i18next'

import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'

import type {
  SystemOneProblem,
  SystemOneQuestion,
  SystemOneVisualAsset,
} from '../../lib/systemone-schema'
import { AssetUploader } from './asset-uploader'
import { QuestionBuilder } from './question-builder'

export type DocumentMode = 'visual' | 'json'

/**
 * The two views of one request document. Visual edits regenerate the JSON text,
 * so the JSON tab always shows what would be sent; JSON edits are converted
 * back into the builder, and a document the builder cannot reproduce keeps the
 * JSON view open with the reason instead of being edited down.
 */
export function DocumentEditor(props: {
  mode: DocumentMode
  jsonText: string
  jsonMessage: string
  questions: SystemOneQuestion[]
  assets: SystemOneVisualAsset[]
  disabled?: boolean
  questionProblems: Map<string, SystemOneProblem[]>
  assetProblems: Map<string, SystemOneProblem[]>
  onModeChange: (mode: DocumentMode) => void
  onJsonTextChange: (text: string) => void
  onQuestionsChange: (questions: SystemOneQuestion[]) => void
  onAssetsChange: (assets: SystemOneVisualAsset[]) => void
}) {
  const { t } = useTranslation()

  return (
    <Tabs
      value={props.mode}
      onValueChange={(value) =>
        props.onModeChange(value === 'json' ? 'json' : 'visual')
      }
    >
      <TabsList aria-label={t('Request builder')}>
        <TabsTrigger value='visual'>{t('Visual')}</TabsTrigger>
        <TabsTrigger value='json'>{t('JSON')}</TabsTrigger>
      </TabsList>

      {props.jsonMessage && (
        <p role='alert' className='text-destructive text-xs'>
          {props.jsonMessage}
        </p>
      )}

      <TabsContent value='visual' className='flex flex-col gap-4'>
        <QuestionBuilder
          questions={props.questions}
          disabled={props.disabled}
          problems={props.questionProblems}
          onChange={props.onQuestionsChange}
        />
        <AssetUploader
          assets={props.assets}
          disabled={props.disabled}
          problems={props.assetProblems}
          onChange={props.onAssetsChange}
        />
      </TabsContent>

      <TabsContent value='json'>
        <Textarea
          aria-label={t('Request JSON')}
          rows={22}
          spellCheck={false}
          className='min-h-80 font-mono text-xs'
          value={props.jsonText}
          disabled={props.disabled}
          onChange={(event) =>
            props.onJsonTextChange(event.currentTarget.value)
          }
        />
      </TabsContent>
    </Tabs>
  )
}
