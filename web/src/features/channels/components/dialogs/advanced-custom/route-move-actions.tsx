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
import { ArrowDown, ArrowDownToLine, ArrowUp, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { TooltipIconButton } from './tooltip-icon-button'

type RouteMoveActionsProps = {
  canMoveUp: boolean
  canMoveDown: boolean
  catchAllOutOfOrder: boolean
  onMoveUp: () => void
  onMoveDown: () => void
  onMoveCatchAllToEnd: () => void
  onRemove: () => void
}

export function RouteMoveActions(props: RouteMoveActionsProps) {
  const { t } = useTranslation()

  return (
    <>
      <TooltipIconButton
        label={t('Move route up')}
        icon={ArrowUp}
        disabled={!props.canMoveUp}
        onClick={props.onMoveUp}
      />
      <TooltipIconButton
        label={t('Move route down')}
        icon={ArrowDown}
        disabled={!props.canMoveDown}
        onClick={props.onMoveDown}
      />
      {props.catchAllOutOfOrder ? (
        <TooltipIconButton
          label={t('Move fallback to end')}
          icon={ArrowDownToLine}
          onClick={props.onMoveCatchAllToEnd}
        />
      ) : null}
      <TooltipIconButton
        label={t('Delete')}
        icon={Trash2}
        onClick={props.onRemove}
      />
    </>
  )
}
