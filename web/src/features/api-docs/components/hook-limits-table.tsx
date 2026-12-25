import { useTranslation } from 'react-i18next'

const LIMIT_ROWS: [string, string][] = [
  ['Script size (user)', '32 KiB'],
  ['Script size (administrator)', '512 KiB'],
  ['Request or answer handed to a script', '1 MiB'],
  ['Buffered answer a response script may rewrite', '1 MiB'],
  ['Run time (administrator)', '200 ms'],
  ['Run time (user)', '100 ms per call, 200 ms per request'],
  ['Memory (administrator instance)', '64 MiB'],
  ['Memory (user instance)', '16 MiB'],
  ['Redaction matches per request', '2048'],
]

export function HookLimitsTable() {
  const { t } = useTranslation()
  return (
    <div className='overflow-x-auto'>
      <table className='w-full text-sm'>
        <tbody>
          {LIMIT_ROWS.map(([label, value]) => (
            <tr key={label} className='border-b last:border-0'>
              <td className='py-2 pe-4'>{t(label, { defaultValue: label })}</td>
              <td className='text-muted-foreground py-2 font-mono text-xs'>
                {value}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
