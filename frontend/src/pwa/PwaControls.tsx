import { useState } from 'react'
import { useIsMutating, useQueryClient } from '@tanstack/react-query'
import { Button } from '../components/ui'
import { useAuthStore } from '../stores/authStore'
import { useUIStore } from '../stores/uiStore'
import { usePwaState } from './state'
import { isUpdateBlocked, useUpdateBlockers } from './updateGuard'
import { applyPwaUpdate, installPwa } from './controller'

export function PwaControls({ enabled = import.meta.env.PROD }: { enabled?: boolean }) {
  const pwa = usePwaState()
  const signedIn = useAuthStore(state => !!state.token)
  const ready = useAuthStore(state => !!state.dataset) && typeof indexedDB !== 'undefined'
  const expired = pwa.signInAgain && !signedIn
  const client = useQueryClient()
  useIsMutating()
  useUIStore()
  useUpdateBlockers()
  const [help, setHelp] = useState(false)
  const blocked = isUpdateBlocked(client)
  const ios = /iPad|iPhone|iPod/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  if (!enabled && !pwa.offline && !expired) return null
  return <aside aria-label="Приложение и подключение" className="border-b border-stone-200 bg-[#fcfbf8] text-stone-700">
    <div className="mx-auto grid max-w-[1480px] gap-2 px-4 py-2 text-xs sm:px-6">
      {expired && <p role="alert">Сессия завершена. Войдите снова в тот же профиль для синхронизации операций с этого устройства.</p>}
      {pwa.offline && <p role="status">Нет сети. Финансовые данные не обновляются. {signedIn && ready ? 'Новые операции можно сохранить на устройстве. Для остальных действий нужна сеть.' : 'Сейчас сохранение требует подключения.'}</p>}
      {enabled && <>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {pwa.shellReady && <span>Оболочка готова к открытию без сети</span>}
          {!pwa.standalone && (pwa.installEvent
            ? <Button type="button" variant="ghost" className="px-2 text-xs" onClick={() => void installPwa()}>Установить</Button>
            : <Button type="button" variant="ghost" className="px-2 text-xs" aria-expanded={help} onClick={() => setHelp((value) => !value)}>Как установить</Button>)}
          {pwa.updateAvailable && pwa.updateDismissed && <Button type="button" variant="ghost" className="px-2 text-xs" onClick={() => usePwaState.setState({ updateDismissed: false })}>Доступно обновление</Button>}
        </div>
        {help && !pwa.standalone && <p>{ios ? 'В Safari откройте «Поделиться» → «На экран Домой».' : 'Откройте меню браузера и выберите установку приложения, если этот пункт доступен.'}</p>}
        {pwa.updateAvailable && !pwa.updateDismissed && <div role="status" className="flex flex-wrap items-center gap-2">
          <span>Доступно обновление.{blocked ? ' Завершите и закройте редактор или детали дня перед обновлением.' : ''}</span>
          <Button type="button" variant="secondary" className="text-xs" disabled={blocked || pwa.applying} onClick={() => applyPwaUpdate()}>{pwa.applying ? 'Обновляем…' : 'Обновить'}</Button>
          <Button type="button" variant="ghost" className="text-xs" disabled={pwa.applying} onClick={() => usePwaState.setState({ updateDismissed: true })}>Позже</Button>
        </div>}
        {pwa.message && <p role="status">{pwa.message}</p>}
      </>}
    </div>
  </aside>
}
