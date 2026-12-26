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
import { zodResolver } from '@hookform/resolvers/zod'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'

import { SettingsSection } from '../components/settings-section'
import { ContentListTable } from './content-list-table'
import { useContentList } from './use-content-list'

type FAQ = {
  id: number
  question: string
  answer: string
}

type FAQSectionProps = {
  enabled: boolean
  data: string
}

const faqSchema = z.object({
  question: z
    .string()
    .min(1, 'Question is required')
    .max(200, 'Question must be less than 200 characters'),
  answer: z
    .string()
    .min(1, 'Answer is required')
    .max(1000, 'Answer must be less than 1000 characters'),
})

type FAQFormValues = z.infer<typeof faqSchema>

const FAQ_FORM_ID = 'faq-form'

export function FAQSection({ enabled, data }: FAQSectionProps) {
  const { t } = useTranslation()
  const list = useContentList<FAQFormValues>({
    data,
    enabled,
    dataKey: 'console_setting.faq',
    enabledKey: 'console_setting.faq_enabled',
  })
  const [showDialog, setShowDialog] = useState(false)
  const [editingFaq, setEditingFaq] = useState<FAQ | null>(null)

  const form = useForm<FAQFormValues>({
    resolver: zodResolver(faqSchema),
    defaultValues: {
      question: '',
      answer: '',
    },
  })

  const handleAdd = () => {
    setEditingFaq(null)
    form.reset({
      question: '',
      answer: '',
    })
    setShowDialog(true)
  }

  const handleEdit = (faq: FAQ) => {
    setEditingFaq(faq)
    form.reset({
      question: faq.question,
      answer: faq.answer,
    })
    setShowDialog(true)
  }

  const handleSubmitForm = (values: FAQFormValues) => {
    list.upsert(values, editingFaq)
    toast.success(
      editingFaq
        ? t('FAQ updated. Click "Save Settings" to apply.')
        : t('FAQ added. Click "Save Settings" to apply.')
    )
    setShowDialog(false)
  }

  return (
    <SettingsSection title={t('FAQ')}>
      <ContentListTable
        list={list}
        onAdd={handleAdd}
        onEdit={handleEdit}
        addLabel={t('Add FAQ')}
        emptyContent={t('No FAQ entries yet. Click "Add FAQ" to create one.')}
        deletePrompt={t('This FAQ entry will be removed from the list.')}
        batchPrompt={(count) =>
          t('{{count}} FAQ entries will be removed from the list.', { count })
        }
        deleted={t('FAQ deleted. Click "Save Settings" to apply.')}
        batchDeleted={(count) =>
          t('{{count}} FAQs deleted. Click "Save Settings" to apply.', {
            count,
          })
        }
        columns={[
          {
            id: 'question',
            header: t('Question'),
            cellClassName: 'max-w-xs truncate font-medium',
            cell: (faq) => faq.question,
          },
          {
            id: 'answer',
            header: t('Answer'),
            cellClassName: 'text-muted-foreground max-w-md truncate',
            cell: (faq) => faq.answer,
          },
        ]}
      />

      <Dialog
        open={showDialog}
        onOpenChange={setShowDialog}
        title={editingFaq ? t('Edit FAQ') : t('Add FAQ')}
        description={t('Create or update frequently asked questions for users')}
        contentClassName='max-w-2xl'
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              onClick={() => setShowDialog(false)}
            >
              {t('Cancel')}
            </Button>
            <Button type='submit' form={FAQ_FORM_ID}>
              {editingFaq ? t('Update') : t('Add')}
            </Button>
          </>
        }
      >
        <Form {...form}>
          <form
            id={FAQ_FORM_ID}
            onSubmit={form.handleSubmit(handleSubmitForm)}
            className='space-y-4'
          >
            <FormField
              control={form.control}
              name='question'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Question')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder={t('How to reset my quota?')}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Maximum 200 characters')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='answer'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Answer')}</FormLabel>
                  <FormControl>
                    <Textarea
                      placeholder={t(
                        'Visit Settings → General and adjust quota options...'
                      )}
                      rows={8}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Maximum 1000 characters. Supports Markdown and HTML.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </form>
        </Form>
      </Dialog>
    </SettingsSection>
  )
}
