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

// Fallback chains (GET and POST /api/fallback, be/internal/httpapi/fallback.go):
// a flat map of the model as the request names it to an ordered provider/model list.
export type Fallback = Record<string, string[]>

export const fallbackQuery = queryOptions({
  queryKey: ['fallback'] as const,
  queryFn: ({ signal }) => api<Fallback>('/api/fallback', { signal }),
})

export const useFallback = () => useQuery(fallbackQuery)

export function useSetFallback() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (v: Fallback) =>
      api<Fallback>('/api/fallback', { method: 'POST', body: { ...v } }),
    onSuccess: (data) => qc.setQueryData(fallbackQuery.queryKey, data),
  })
}

// Vision fusion (GET and POST /api/vision, be/internal/httpapi/vision.go).
// An empty model turns the feature off; noVision lists model ids without vision.
export interface Vision {
  model: string
  noVision: string[]
}

export const visionQuery = queryOptions({
  queryKey: ['vision'] as const,
  queryFn: ({ signal }) => api<Vision>('/api/vision', { signal }),
})

export const useVision = () => useQuery(visionQuery)

export function useSetVision() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (v: Vision) =>
      api<Vision>('/api/vision', { method: 'POST', body: { ...v } }),
    onSuccess: (data) => qc.setQueryData(visionQuery.queryKey, data),
  })
}

export function useSetRouting() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (v: Routing) =>
      api<Routing>('/api/routing', { method: 'POST', body: { ...v } }),
    onSuccess: (data) => qc.setQueryData(routingQuery.queryKey, data),
  })
}
