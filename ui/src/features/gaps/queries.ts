import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createGapReport, getGapChat, getGapReport, getGapStatus, listGapReports, listUnseenGapUpdates, markGapReportSeen, type GapFileView, type GapReport } from '../../api'
import { ApiError } from '../../lib/http'
import type { AttentionEntry } from '..'

const GAPS = ['gaps'] as const

/**
 * Whether Report a gap is on. It changes with the platform's config, which an admin can change while a page
 * stays open for days, so it is read again whenever the person comes back to the page.
 */
export function useGapStatus() {
  return useQuery({
    queryKey: [...GAPS, 'status'],
    queryFn: async () => (await getGapStatus({ throwOnError: true })).data,
    refetchOnWindowFocus: true,
  })
}

/** The sidebar shows Report a gap only while it is on. */
export function useGapsShown(): boolean {
  return useGapStatus().data?.enabled === true
}

/** Every report, for the team that works on them (GET /api/gaps?all=true); off for anyone else. */
export function useAllGapReports(reviewer: boolean) {
  return useQuery({
    queryKey: [...GAPS, 'all'],
    enabled: reviewer,
    queryFn: async () => (await listGapReports({ query: { all: true }, throwOnError: true })).data ?? [],
  })
}

/** The person's reports whose issue has updates they have not seen, read again every minute; none while Report a gap is off. */
export function useUnseenGapUpdates() {
  const on = useGapsShown()
  return useQuery({
    queryKey: [...GAPS, 'unseen'],
    enabled: on,
    queryFn: async () => (await listUnseenGapUpdates({ throwOnError: true })).data ?? [],
    refetchInterval: 60_000,
  })
}

/** The person's reports with updates, as "Needs your attention" items. */
export function useGapsAttention(): AttentionEntry[] {
  return (useUnseenGapUpdates().data ?? []).map((r) => ({
    key: `gap:${r.id}`,
    to: `/reports/${encodeURIComponent(r.id)}`,
    name: r.title,
    note: `${r.updates} ${r.updates === 1 ? 'update' : 'updates'} on its issue`,
    failed: false,
    action: 'See',
  }))
}

/** Marks a report's updates seen; the sidebar count reads again. */
export function useMarkGapSeen() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => {
      await markGapReportSeen({ path: { id }, throwOnError: true })
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: [...GAPS, 'unseen'] }),
  })
}

/** The reports the person sent, newest first. */
export function useGapReports() {
  return useQuery({ queryKey: [...GAPS, 'list'], queryFn: async () => (await listGapReports({ throwOnError: true })).data ?? [] })
}

export function useGapReport(id: string) {
  return useQuery({ queryKey: [...GAPS, 'one', id], queryFn: async () => (await getGapReport({ path: { id }, throwOnError: true })).data })
}

/** A chat attached to a report, as it was sent. */
export function useGapChat(id: string, chat: string) {
  return useQuery({ queryKey: [...GAPS, 'chat', id, chat], queryFn: async () => (await getGapChat({ path: { id, chat }, throwOnError: true })).data })
}

export function useSendGapReport() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: GapReport) => (await createGapReport({ body, throwOnError: true })).data,
    onSuccess: () => qc.invalidateQueries({ queryKey: [...GAPS, 'list'] }),
  })
}

/** Uploads one picture for the report being written; it waits for that report's files. */
export async function uploadGapFile(file: File): Promise<GapFileView> {
  const res = await fetch(`/api/gaps/files?name=${encodeURIComponent(file.name)}`, {
    method: 'PUT',
    body: file,
    headers: { 'Content-Type': file.type || 'application/octet-stream', 'X-Javo-Request': '1' },
  })
  let body: unknown = {}
  try {
    body = await res.json()
  } catch {
    // A proxy's page, not the gateway's answer.
  }
  if (!res.ok) throw new ApiError(res.status, body, res.headers)
  return body as GapFileView
}
