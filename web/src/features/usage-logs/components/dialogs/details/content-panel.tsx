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
import { Check, Copy } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'

// The log content, or the rendered operation text for audit logs
export function ContentPanel(props: { details: string }) {
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({ notify: false })

  if (!props.details) return null

  return (
    <div className='space-y-1.5'>
      <Label className='text-xs font-semibold'>{t('Content')}</Label>
      <div className='bg-muted/30 relative min-w-0 overflow-hidden rounded-md border p-2.5'>
        <Button
          variant='ghost'
          size='sm'
          className='absolute top-1.5 right-1.5 h-5 w-5 p-0'
          onClick={() => copyToClipboard(props.details)}
          title={t('Copy to clipboard')}
          aria-label={t('Copy to clipboard')}
        >
          {copiedText === props.details ? (
            <Check className='size-3 text-green-600' />
          ) : (
            <Copy className='size-3' />
          )}
        </Button>
        <p className='min-w-0 pr-6 text-xs leading-relaxed break-all whitespace-pre-wrap sm:wrap-break-word'>
          {props.details}
        </p>
      </div>
    </div>
  )
}
