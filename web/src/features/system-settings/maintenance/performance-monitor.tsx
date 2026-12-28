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
import { toast } from 'sonner'

import { StatusBadge } from '@/components/status-badge'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'

import { formatBytes, type PerformanceStats } from './performance-form'

export function PerformanceMonitor(props: {
  stats: PerformanceStats | null
  fetchStats: () => Promise<void>
}) {
  const { t } = useTranslation()
  const { stats, fetchStats } = props
  const clearDiskCache = async () => {
    try {
      const res = await api.delete('/api/performance/disk_cache')
      if (res.data.success) {
        toast.success(t('Disk cache cleared'))
        fetchStats()
      } else {
        handleServerError(res.data)
      }
    } catch (error) {
      handleServerError(error, t('Cleanup failed'))
    }
  }

  const resetStats = async () => {
    try {
      const res = await api.post('/api/performance/reset_stats')
      if (res.data.success) {
        toast.success(t('Statistics reset'))
        fetchStats()
      } else {
        handleServerError(res.data)
      }
    } catch (error) {
      handleServerError(error, t('Reset failed'))
    }
  }

  const forceGC = async () => {
    try {
      const res = await api.post('/api/performance/gc')
      if (res.data.success) {
        toast.success(t('GC executed'))
        fetchStats()
      } else {
        handleServerError(res.data)
      }
    } catch (error) {
      handleServerError(error, t('GC execution failed'))
    }
  }

  const diskCachePercent =
    stats?.cache_stats?.disk_cache_max_bytes &&
    stats.cache_stats.disk_cache_max_bytes > 0
      ? Math.round(
          (stats.cache_stats.current_disk_usage_bytes /
            stats.cache_stats.disk_cache_max_bytes) *
            100
        )
      : 0

  return (
    <div className='space-y-4'>
      <div className='flex items-center gap-2'>
        <h4 className='font-medium'>{t('Performance Monitor')}</h4>
        <Button variant='outline' size='sm' onClick={fetchStats}>
          {t('Refresh Stats')}
        </Button>
        <AlertDialog>
          <AlertDialogTrigger render={<Button variant='outline' size='sm' />}>
            {t('Clean up inactive cache')}
          </AlertDialogTrigger>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>
                {t('Confirm cleanup of inactive disk cache?')}
              </AlertDialogTitle>
              <AlertDialogDescription>
                {t(
                  'This will delete temporary cache files that have not been used for more than 10 minutes'
                )}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>{t('Cancel')}</AlertDialogCancel>
              <AlertDialogAction variant='destructive' onClick={clearDiskCache}>
                {t('Confirm')}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
        <Button variant='outline' size='sm' onClick={resetStats}>
          {t('Reset Stats')}
        </Button>
        <Button variant='outline' size='sm' onClick={forceGC}>
          {t('Run GC')}
        </Button>
      </div>

      {stats && (
        <>
          <div className='grid grid-cols-1 gap-4 md:grid-cols-2'>
            <div className='space-y-2 rounded-lg border p-4'>
              <p className='text-sm font-medium'>
                {t('Request Body Disk Cache')}
              </p>
              <Progress value={diskCachePercent} />
              <div className='text-muted-foreground flex justify-between text-xs'>
                <span>
                  {formatBytes(
                    stats.cache_stats?.current_disk_usage_bytes ?? 0
                  )}{' '}
                  / {formatBytes(stats.cache_stats?.disk_cache_max_bytes ?? 0)}
                </span>
                <span>
                  {t('Active Files')}:{' '}
                  {stats.cache_stats?.active_disk_files ?? 0}
                </span>
              </div>
              <StatusBadge variant='neutral' copyable={false}>
                {t('Disk Hits')}: {stats.cache_stats?.disk_cache_hits ?? 0}
              </StatusBadge>
            </div>
            <div className='space-y-2 rounded-lg border p-4'>
              <p className='text-sm font-medium'>
                {t('Request Body Memory Cache')}
              </p>
              <div className='text-muted-foreground flex justify-between text-xs'>
                <span>
                  {t('Current Cache Size')}:{' '}
                  {formatBytes(
                    stats.cache_stats?.current_memory_usage_bytes ?? 0
                  )}
                </span>
                <span>
                  {t('Active Cache Count')}:{' '}
                  {stats.cache_stats?.active_memory_buffers ?? 0}
                </span>
              </div>
              <StatusBadge variant='neutral' copyable={false}>
                {t('Memory Hits')}: {stats.cache_stats?.memory_cache_hits ?? 0}
              </StatusBadge>
            </div>
          </div>

          {stats.disk_space_info && stats.disk_space_info.total > 0 && (
            <div className='rounded-lg border p-4'>
              <p className='mb-2 text-sm font-medium'>
                {t('Cache Directory Disk Space')}
              </p>
              <Progress
                value={Math.round(stats.disk_space_info.used_percent)}
              />
              <div className='text-muted-foreground mt-2 flex justify-between text-xs'>
                <span>
                  {t('Used')}: {formatBytes(stats.disk_space_info.used)}
                </span>
                <span>
                  {t('Available')}: {formatBytes(stats.disk_space_info.free)}
                </span>
                <span>
                  {t('Total')}: {formatBytes(stats.disk_space_info.total)}
                </span>
              </div>
            </div>
          )}

          {stats.memory_stats && (
            <div className='rounded-lg border p-4'>
              <p className='mb-2 text-sm font-medium'>
                {t('System Memory Stats')}
              </p>
              <div className='grid grid-cols-2 gap-2 text-xs md:grid-cols-5'>
                <div>
                  <span className='text-muted-foreground'>
                    {t('Allocated Memory')}:
                  </span>{' '}
                  {formatBytes(stats.memory_stats.alloc)}
                </div>
                <div>
                  <span className='text-muted-foreground'>
                    {t('Total Allocated')}:
                  </span>{' '}
                  {formatBytes(stats.memory_stats.total_alloc)}
                </div>
                <div>
                  <span className='text-muted-foreground'>
                    {t('System Memory')}:
                  </span>{' '}
                  {formatBytes(stats.memory_stats.sys)}
                </div>
                <div>
                  <span className='text-muted-foreground'>
                    {t('GC Count')}:
                  </span>{' '}
                  {stats.memory_stats.num_gc}
                </div>
                <div>
                  <span className='text-muted-foreground'>
                    {t('Goroutines:')}
                  </span>{' '}
                  {stats.memory_stats.num_goroutine}
                </div>
              </div>
            </div>
          )}

          {stats.disk_cache_info && (
            <div className='rounded-lg border p-4'>
              <p className='mb-2 text-sm font-medium'>
                {t('Cache Directory Info')}
              </p>
              <div className='grid grid-cols-3 gap-2 text-xs'>
                <div>
                  <span className='text-muted-foreground'>
                    {t('Cache Directory')}:
                  </span>{' '}
                  <span className='font-mono'>
                    {stats.disk_cache_info.path}
                  </span>
                </div>
                <div>
                  <span className='text-muted-foreground'>
                    {t('Directory File Count')}:
                  </span>{' '}
                  {stats.disk_cache_info.file_count}
                </div>
                <div>
                  <span className='text-muted-foreground'>
                    {t('Directory Total Size')}:
                  </span>{' '}
                  {formatBytes(stats.disk_cache_info.total_size)}
                </div>
              </div>
            </div>
          )}
        </>
      )}
    </div>
  )
}
