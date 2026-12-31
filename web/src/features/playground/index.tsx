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
import { getRouteApi, useNavigate } from '@tanstack/react-router'
import { CodeXmlIcon } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PromptInputButton } from '@/components/ai-elements/prompt-input'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useIsAdmin } from '@/hooks/use-admin'
import { useAuthStore } from '@/stores/auth-store'

import { PlaygroundChat } from './components/chat/playground-chat'
import { PlaygroundHookPanel } from './components/hook/playground-hook-panel'
import { PlaygroundInput } from './components/input/playground-input'
import { ModelFingerprint } from './components/model-fingerprint'
import { PlaygroundSystemOne } from './components/playground-systemone'
import { PlaygroundTools } from './components/playground-tools'
import { ReplayWorkbench } from './components/replay/replay-workbench'
import {
  useChatHandler,
  usePlaygroundConversation,
  usePlaygroundOptions,
  usePlaygroundState,
} from './hooks'
import { buildChatCompletionPayload } from './lib/streaming/payload-builder'

const playgroundRoute = getRouteApi('/_authenticated/playground/')

export function Playground() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const options = playgroundRoute.useSearch()
  const admin = useIsAdmin()
  const active = options.mode === 'replay' && !admin ? 'chat' : options.mode
  const [openedReplay, setOpenedReplay] = useState(active === 'replay')
  const endpoint = options.endpoint ?? 'moonshot/search'
  const group = options.group ?? ''

  return (
    <Tabs
      value={active ?? 'chat'}
      className='size-full min-h-0'
      onValueChange={(mode) => {
        if (admin && (mode === 'replay' || active === 'replay')) {
          setOpenedReplay(true)
        }
        const nextMode =
          mode === 'tools' ||
          mode === 'systemone' ||
          (admin && mode === 'replay')
            ? mode
            : undefined
        void navigate({
          to: '/playground',
          search: { ...options, mode: nextMode },
        })
      }}
    >
      <TabsList
        aria-label={t('Playground mode')}
        className='no-scrollbar mx-auto mt-3 max-w-full shrink-0 justify-start overflow-x-auto'
      >
        <TabsTrigger value='chat'>{t('Chat')}</TabsTrigger>
        <TabsTrigger value='tools'>{t('Tools')}</TabsTrigger>
        <TabsTrigger value='systemone'>{t('Decisions')}</TabsTrigger>
        {admin && <TabsTrigger value='replay'>{t('Replay')}</TabsTrigger>}
      </TabsList>
      {admin && userId != null && (openedReplay || active === 'replay') && (
        <TabsContent
          value='replay'
          keepMounted
          className='min-h-0 overflow-y-auto'
        >
          <ReplayWorkbench
            key={`${userId}:${options.replay_id ?? ''}`}
            snapshotId={options.replay_id}
          />
        </TabsContent>
      )}
      <TabsContent value='chat' keepMounted className='min-h-0'>
        <ChatPlayground
          activeUserId={(active ?? 'chat') === 'chat' ? userId : undefined}
        />
      </TabsContent>
      <TabsContent
        value='tools'
        keepMounted
        className='min-h-0 overflow-y-auto'
      >
        {userId != null && (
          <PlaygroundTools
            userId={userId}
            endpoint={endpoint}
            group={group}
            model={options.model}
          />
        )}
      </TabsContent>
      <TabsContent
        value='systemone'
        keepMounted
        className='min-h-0 overflow-y-auto'
      >
        {userId != null && (
          <PlaygroundSystemOne userId={userId} group={group} />
        )}
      </TabsContent>
    </Tabs>
  )
}

function ChatPlayground(props: { activeUserId?: number }) {
  const { t } = useTranslation()
  const ownGroup = useAuthStore((state) => state.auth.user?.group)
  const {
    config,
    parameterEnabled,
    messages,
    isLoadingMessages,
    models,
    groups,
    updateMessages,
    setModels,
    setGroups,
    updateConfig,
    updateParameterEnabled,
    clearMessages,
  } = usePlaygroundState()

  const { sendChat, stopGeneration, isGenerating } = useChatHandler({
    config,
    parameterEnabled,
    onMessageUpdate: updateMessages,
  })

  const {
    editingMessageKey,
    handleSendMessage,
    handleRegenerateMessage,
    handleEditMessage,
    handleEditOpenChange,
    applyEdit,
    handleDeleteMessage,
  } = usePlaygroundConversation({
    messages,
    updateMessages,
    sendChat,
  })

  const handleClearMessages = () => {
    handleEditOpenChange(false)
    clearMessages()
  }

  const { isLoadingModels } = usePlaygroundOptions({
    currentGroup: config.group,
    currentModel: config.model,
    setGroups,
    setModels,
    updateConfig,
  })

  const [hookOpen, setHookOpen] = useState(false)
  const requestPreview = JSON.stringify(
    buildChatCompletionPayload(messages, config, parameterEnabled),
    null,
    2
  )

  return (
    <div className='relative flex size-full min-h-0 flex-col overflow-hidden'>
      {/* Full-width scroll container: scrolling works even over side whitespace */}
      <div className='flex min-h-0 flex-1 flex-col overflow-hidden'>
        <PlaygroundChat
          messages={messages}
          isLoadingMessages={isLoadingMessages}
          onRegenerateMessage={handleRegenerateMessage}
          onEditMessage={handleEditMessage}
          onDeleteMessage={handleDeleteMessage}
          onSelectPrompt={handleSendMessage}
          isGenerating={isGenerating}
          editingKey={editingMessageKey}
          onCancelEdit={handleEditOpenChange}
          onSaveEdit={(newContent) => applyEdit(newContent, false)}
          onSaveEditAndSubmit={(newContent) => applyEdit(newContent, true)}
        />
      </div>

      {/* Input area: center content and constrain to the same container width */}
      <div className='mx-auto w-full max-w-4xl'>
        <PlaygroundInput
          config={config}
          disabled={isGenerating}
          groups={groups}
          groupValue={config.group}
          isGenerating={isGenerating}
          isModelLoading={isLoadingModels}
          modelValue={config.model}
          models={models}
          onGroupChange={(value) => updateConfig('group', value)}
          onConfigChange={updateConfig}
          onClearMessages={handleClearMessages}
          onModelChange={(value) => updateConfig('model', value)}
          onParameterEnabledChange={updateParameterEnabled}
          onStop={stopGeneration}
          onSubmit={handleSendMessage}
          parameterEnabled={parameterEnabled}
          hasMessages={messages.length > 0}
        >
          {props.activeUserId != null && (
            <ModelFingerprint
              userId={props.activeUserId}
              model={config.model}
              group={config.group || ownGroup || ''}
              disabled={isGenerating || isLoadingModels}
            />
          )}
          <PromptInputButton
            aria-label={t('Temporary hook')}
            title={t('Temporary hook')}
            className='text-muted-foreground hover:text-foreground'
            onClick={() => setHookOpen(true)}
          >
            <CodeXmlIcon size={16} />
          </PromptInputButton>
        </PlaygroundInput>
        <PlaygroundHookPanel
          open={hookOpen}
          onOpenChange={setHookOpen}
          requestBody={requestPreview}
          model={config.model}
          group={config.group}
        />
      </div>
    </div>
  )
}
