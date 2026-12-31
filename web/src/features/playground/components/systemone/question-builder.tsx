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
import { PlusIcon, Trash2Icon, CopyIcon } from 'lucide-react'
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'

import {
  SYSTEM_ONE_LIMITS,
  SYSTEM_ONE_QUESTION_TYPES,
  problemText,
  type SystemOneChoiceOption,
  type SystemOneProblem,
  type SystemOneQuestion,
  type SystemOneQuestionType,
  type SystemOneTranslator,
} from '../../lib/systemone-schema'

function typeLabel(
  type: SystemOneQuestionType,
  t: SystemOneTranslator
): string {
  switch (type) {
    case 'noul':
      return t('Noul')
    case 'choice':
      return t('Choice')
    case 'score':
      return t('Score')
    case 'box':
      return t('Box')
  }
}

/** Keeps a renamed row from collapsing into the key of the one before it. */
function uniqueName(base: string, taken: string[]): string {
  if (!taken.includes(base)) return base
  let index = 2
  while (taken.includes(`${base}_${index}`)) index += 1
  return `${base}_${index}`
}

function NameField(props: {
  id: string
  value: string
  onChange: (value: string) => void
  label: string
  disabled?: boolean
}) {
  return (
    <Field className='min-w-0 flex-1'>
      <FieldLabel htmlFor={props.id}>{props.label}</FieldLabel>
      <Input
        id={props.id}
        value={props.value}
        disabled={props.disabled}
        onChange={(event) => props.onChange(event.currentTarget.value)}
      />
    </Field>
  )
}

function ChoiceOptions(props: {
  options: SystemOneChoiceOption[]
  disabled?: boolean
  onChange: (options: SystemOneChoiceOption[]) => void
}) {
  const { t } = useTranslation()
  const baseId = useId()
  const atLimit = props.options.length >= SYSTEM_ONE_LIMITS.choiceOptions

  return (
    <div className='flex flex-col gap-2'>
      {props.options.map((option, index) => (
        // eslint-disable-next-line react/no-array-index-key -- Option rows have no identity of their own; the index keeps focus on the row being edited.
        <div key={index} className='flex flex-wrap items-end gap-2'>
          <NameField
            id={`${baseId}-option-${index}`}
            label={t('Name')}
            value={option.name}
            disabled={props.disabled}
            onChange={(name) => {
              const next = [...props.options]
              next[index] = { ...option, name }
              props.onChange(next)
            }}
          />
          <Field className='min-w-0 flex-[2]'>
            <FieldLabel htmlFor={`${baseId}-description-${index}`}>
              {t('Description')}
            </FieldLabel>
            <Input
              id={`${baseId}-description-${index}`}
              value={option.description ?? ''}
              disabled={props.disabled}
              onChange={(event) => {
                const next = [...props.options]
                next[index] = {
                  ...option,
                  description: event.currentTarget.value,
                }
                props.onChange(next)
              }}
            />
          </Field>
          <Button
            type='button'
            variant='ghost'
            size='icon-sm'
            aria-label={t('Remove')}
            disabled={props.disabled || props.options.length <= 1}
            onClick={() =>
              props.onChange(props.options.filter((_, at) => at !== index))
            }
          >
            <Trash2Icon />
          </Button>
        </div>
      ))}
      <div className='flex items-center gap-2'>
        <Button
          type='button'
          variant='outline'
          size='xs'
          disabled={props.disabled || atLimit}
          onClick={() =>
            props.onChange([
              ...props.options,
              {
                name: uniqueName(
                  'option',
                  props.options.map((o) => o.name)
                ),
                description: '',
              },
            ])
          }
        >
          <PlusIcon />
          {t('Add')}
        </Button>
        <span className='text-muted-foreground text-xs tabular-nums'>
          {props.options.length} / {SYSTEM_ONE_LIMITS.choiceOptions}
        </span>
      </div>
    </div>
  )
}

function ScoreLevels(props: {
  levels: string[]
  disabled?: boolean
  onChange: (levels: string[]) => void
}) {
  const { t } = useTranslation()
  const atLimit = props.levels.length >= SYSTEM_ONE_LIMITS.scoreLevels

  return (
    <div className='flex flex-col gap-2'>
      {props.levels.map((level, index) => (
        // eslint-disable-next-line react/no-array-index-key -- Level rows have no identity of their own; the index keeps focus on the row being edited.
        <div key={index} className='flex items-center gap-2'>
          <span className='text-muted-foreground w-4 text-right text-xs tabular-nums'>
            {index}
          </span>
          <Input
            aria-label={t('Levels')}
            value={level}
            disabled={props.disabled}
            onChange={(event) => {
              const next = [...props.levels]
              next[index] = event.currentTarget.value
              props.onChange(next)
            }}
          />
          <Button
            type='button'
            variant='ghost'
            size='icon-sm'
            aria-label={t('Remove')}
            disabled={props.disabled || props.levels.length <= 1}
            onClick={() =>
              props.onChange(props.levels.filter((_, at) => at !== index))
            }
          >
            <Trash2Icon />
          </Button>
        </div>
      ))}
      <div className='flex items-center gap-2'>
        <Button
          type='button'
          variant='outline'
          size='xs'
          disabled={props.disabled || atLimit}
          onClick={() =>
            props.onChange([
              ...props.levels,
              `level ${props.levels.length + 1}`,
            ])
          }
        >
          <PlusIcon />
          {t('Add')}
        </Button>
        <span className='text-muted-foreground text-xs tabular-nums'>
          {props.levels.length} / {SYSTEM_ONE_LIMITS.scoreLevels}
        </span>
      </div>
    </div>
  )
}

/**
 * Edits one question. Its type may be switched without losing the instructions
 * already written, but the type-specific field starts from its own default,
 * because a choice list cannot become a score list.
 */
function QuestionCard(props: {
  native?: 'openai_decisions' | 'gemini_decisions'
  question: SystemOneQuestion
  index: number
  disabled?: boolean
  problems: SystemOneProblem[]
  onChange: (question: SystemOneQuestion) => void
  onRemove: () => void
  onDuplicate: () => void
  canRemove: boolean
}) {
  const { t } = useTranslation()
  const baseId = useId()
  const question = props.question

  function changeType(type: SystemOneQuestionType) {
    if (type === question.type) return
    const instructions = question.instructions
    switch (type) {
      case 'noul':
        props.onChange({ name: question.name, type, instructions })
        break
      case 'choice':
        props.onChange({
          name: question.name,
          type,
          instructions,
          options: [
            { name: 'yes', description: '' },
            { name: 'no', description: '' },
          ],
        })
        break
      case 'score':
        props.onChange({
          name: question.name,
          type,
          instructions,
          levels: ['low', 'medium', 'high'],
        })
        break
      case 'box':
        props.onChange({ name: question.name, type, instructions })
        break
    }
  }

  return (
    <li
      data-slot='systemone-question'
      className='bg-card flex flex-col gap-3 rounded-lg border p-3'
    >
      <div className='flex flex-wrap items-end gap-2'>
        <NameField
          id={`${baseId}-name`}
          label={t('Name')}
          value={question.name}
          disabled={props.disabled}
          onChange={(name) => props.onChange({ ...question, name })}
        />
        <Field className='w-36'>
          <FieldLabel htmlFor={`${baseId}-type`}>{t('Type')}</FieldLabel>
          <NativeSelect
            id={`${baseId}-type`}
            value={question.type}
            disabled={props.disabled}
            onChange={(event) =>
              changeType(event.currentTarget.value as SystemOneQuestionType)
            }
          >
            {SYSTEM_ONE_QUESTION_TYPES.filter(
              (type) => !props.native || type !== 'box'
            ).map((type) => (
              <NativeSelectOption key={type} value={type}>
                {props.native === 'openai_decisions' && type === 'noul'
                  ? 'Predicate'
                  : typeLabel(type, t)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          aria-label={t('Duplicate')}
          disabled={props.disabled}
          onClick={props.onDuplicate}
        >
          <CopyIcon />
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          aria-label={t('Remove question')}
          disabled={props.disabled || !props.canRemove}
          onClick={props.onRemove}
        >
          <Trash2Icon />
        </Button>
      </div>

      <Field>
        <FieldLabel htmlFor={`${baseId}-instructions`}>
          {t('Instructions')}
        </FieldLabel>
        <Textarea
          id={`${baseId}-instructions`}
          rows={2}
          value={question.instructions ?? ''}
          disabled={props.disabled}
          onChange={(event) =>
            props.onChange({
              ...question,
              instructions: event.currentTarget.value,
            })
          }
        />
      </Field>

      {question.type === 'noul' && props.native !== 'openai_decisions' && (
        <div className='grid gap-2 sm:grid-cols-2'>
          <Field>
            <FieldLabel htmlFor={`${baseId}-true`}>
              {t('True criteria')}
            </FieldLabel>
            <Textarea
              id={`${baseId}-true`}
              rows={2}
              value={question.trueCriteria ?? ''}
              disabled={props.disabled}
              onChange={(event) =>
                props.onChange({
                  ...question,
                  trueCriteria: event.currentTarget.value,
                })
              }
            />
          </Field>
          <Field>
            <FieldLabel htmlFor={`${baseId}-false`}>
              {t('False criteria')}
            </FieldLabel>
            <Textarea
              id={`${baseId}-false`}
              rows={2}
              value={question.falseCriteria ?? ''}
              disabled={props.disabled}
              onChange={(event) =>
                props.onChange({
                  ...question,
                  falseCriteria: event.currentTarget.value,
                })
              }
            />
          </Field>
        </div>
      )}

      {question.type === 'choice' && (
        <ChoiceOptions
          options={question.options}
          disabled={props.disabled}
          onChange={(options) => props.onChange({ ...question, options })}
        />
      )}

      {question.type === 'score' && (
        <ScoreLevels
          levels={question.levels}
          disabled={props.disabled}
          onChange={(levels) => props.onChange({ ...question, levels })}
        />
      )}

      {question.type === 'box' && (
        <FieldDescription>
          {t('A box question needs the image it points into.')}
        </FieldDescription>
      )}

      {props.problems.length > 0 && (
        <ul className='text-destructive flex flex-col gap-1 text-xs'>
          {props.problems.map((item) => (
            <li key={`${item.loc.join('.')}:${item.message}`}>
              {problemText(item, t)}
            </li>
          ))}
        </ul>
      )}
    </li>
  )
}

/**
 * Edits every question of the request. A question owns its name, because the
 * relay keys the answers by it, so the builder refuses to remove the last one
 * and renames a duplicate rather than sending two questions under one key.
 */
export function QuestionBuilder(props: {
  native?: 'openai_decisions' | 'gemini_decisions'
  questions: SystemOneQuestion[]
  disabled?: boolean
  problems: Map<string, SystemOneProblem[]>
  onChange: (questions: SystemOneQuestion[]) => void
}) {
  const { t } = useTranslation()

  return (
    <div className='flex flex-col gap-3'>
      {props.questions.length === 0 ? (
        <p className='text-muted-foreground text-sm'>
          {t('At least one question is required.')}
        </p>
      ) : (
        <ul className='flex flex-col gap-3'>
          {props.questions.map((question, index) => (
            <QuestionCard
              // eslint-disable-next-line react/no-array-index-key -- Questions are edited in place and may share a name while being renamed.
              key={index}
              question={question}
              native={props.native}
              index={index}
              disabled={props.disabled}
              problems={props.problems.get(question.name.trim()) ?? []}
              canRemove={props.questions.length > 1}
              onChange={(next) => {
                const questions = [...props.questions]
                questions[index] = next
                props.onChange(questions)
              }}
              onRemove={() =>
                props.onChange(props.questions.filter((_, at) => at !== index))
              }
              onDuplicate={() => {
                const copy = {
                  ...question,
                  name: uniqueName(
                    question.name,
                    props.questions.map((entry) => entry.name)
                  ),
                } as SystemOneQuestion
                const questions = [...props.questions]
                questions.splice(index + 1, 0, copy)
                props.onChange(questions)
              }}
            />
          ))}
        </ul>
      )}
      <Button
        type='button'
        variant='outline'
        size='sm'
        className='self-start'
        disabled={props.disabled}
        onClick={() => {
          props.onChange([
            ...props.questions,
            {
              name: uniqueName(
                'question',
                props.questions.map((entry) => entry.name)
              ),
              type: 'noul',
            },
          ])
        }}
      >
        <PlusIcon />
        {t('Add question')}
      </Button>
    </div>
  )
}
