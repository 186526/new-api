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
/** The example models the workbench offers as a starting point. */
import type { SystemOneVisualModel } from './model'

export const SYSTEM_ONE_PRESETS: {
  id: string
  label: string
  model: SystemOneVisualModel
}[] = [
  {
    id: 'choice-score',
    label: 'Choice + Score',
    model: {
      model: '',
      state: {
        kind: 'string',
        text: 'A queue drops messages when the consumer is slower than the producer.',
      },
      questions: [
        {
          name: 'verdict',
          type: 'choice',
          instructions: 'Is the queue lossy?',
          options: [
            { name: 'lossy', description: 'Messages can be lost.' },
            { name: 'reliable', description: 'No message is lost.' },
          ],
        },
        {
          name: 'confidence',
          type: 'score',
          instructions: 'How sure are you about the verdict?',
          levels: ['unsure', 'fairly sure', 'certain'],
        },
      ],
      assets: [],
    },
  },
  {
    id: 'noul',
    label: 'Boolean (noul)',
    model: {
      model: '',
      state: {
        kind: 'string',
        text: 'The user wrote: "Please cancel my subscription immediately and refund this month."',
      },
      questions: [
        {
          name: 'wants_cancellation',
          type: 'noul',
          instructions: 'Is the user asking to cancel their subscription?',
        },
        {
          name: 'wants_refund',
          type: 'noul',
          instructions: 'Is the user requesting a refund?',
        },
      ],
      assets: [],
    },
  },
]
