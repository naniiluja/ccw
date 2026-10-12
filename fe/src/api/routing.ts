// Request-class routing (GET and POST /api/routing, be/internal/httpapi/routing.go).
// An empty class string means the class has no mapping.
import {
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { api } from './client'

export interface Routing {
  background: string
  think: string
  longContext: string
  webSearch: string
  image: string
  longContextThreshold: number
}

export const routingQuery = queryOptions({
  queryKey: ['routing'] as const,
  queryFn: ({ signal }) => api<Routing>('/api/routing', { signal }),
})

export const useRouting = () => useQuery(routingQuery)

export function useSetRouting() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (v: Routing) =>
      api<Routing>('/api/routing', { method: 'POST', body: { ...v } }),
    onSuccess: (data) => qc.setQueryData(routingQuery.queryKey, data),
  })
}
