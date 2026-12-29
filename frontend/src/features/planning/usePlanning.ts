import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { apiRequest } from '../../api/client'
import { queryKeys, useSession } from '../../api/hooks'
import { usePwaState } from '../../pwa/state'
import { baselineSchema, planningError } from './contract'

export function usePlanning(date: string, enabled = true) {
  const session = useSession()
  const { sessionId } = session
  const offline = usePwaState(state => state.offline)
  const client = useQueryClient()
  const query = useQuery({
    queryKey: [...queryKeys.session(sessionId), 'planning'],
    queryFn: ({ signal }) => apiRequest('/planning', baselineSchema, { session, signal }),
    enabled: !!session.token && enabled && !offline, retry: false, networkMode: 'always', gcTime: 0,
  })

  // Target and plan settings have their own revisions and do not update the financial version.
  useEffect(() => client.getQueryCache().subscribe(event => {
    if (event.type !== 'updated') return
    const [scope, owner, key] = event.query.queryKey
    if (scope !== 'private' || owner !== sessionId) return
    if ((key === 'goal-progress' && event.action.type === 'invalidate') ||
        (key === 'goal-plan' && event.action.type === 'fetch' && event.query.queryKey.at(-1) !== '0')) {
      void client.invalidateQueries({ queryKey: [...queryKeys.session(sessionId), 'planning'] })
    }
  }), [client, sessionId])

  const loading = !offline && (query.isFetching || query.isPending)
  const error = offline ? 'Прогноз доступен при подключении к сети.'
    : loading ? '' : query.error ? planningError(query.error)
    : query.data?.today !== date ? 'День изменился. Обновите прогноз.' : ''
  const budget = !error && query.data?.today === date ? query.data : undefined
  return { sessionId, budget, draftBase: query.data, loading, error, offline, refresh: () => void query.refetch() }
}
