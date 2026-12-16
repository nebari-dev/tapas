import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createGapReport, getGapReport, getGapStatus, listGapReports, type GapReport } from '../../api'

const GAPS = ['gaps'] as const

/** Whether Report a gap is on; read once a session, as it changes only with the platform's config. */
export function useGapStatus() {
  return useQuery({
    queryKey: [...GAPS, 'status'],
    queryFn: async () => (await getGapStatus({ throwOnError: true })).data,
    staleTime: Infinity,
  })
}

/** The sidebar shows Report a gap only while it is on. */
export function useGapsShown(): boolean {
  return useGapStatus().data?.enabled === true
}

/** The reports the person sent, newest first. */
export function useGapReports() {
  return useQuery({ queryKey: [...GAPS, 'list'], queryFn: async () => (await listGapReports({ throwOnError: true })).data ?? [] })
}

export function useGapReport(id: string) {
  return useQuery({ queryKey: [...GAPS, 'one', id], queryFn: async () => (await getGapReport({ path: { id }, throwOnError: true })).data })
}

export function useSendGapReport() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: GapReport) => (await createGapReport({ body, throwOnError: true })).data,
    onSuccess: () => qc.invalidateQueries({ queryKey: [...GAPS, 'list'] }),
  })
}
