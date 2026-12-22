import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { decideApprovalRequest, getApprovalRequest, listApprovalRequests, listPlans, type ApprovalRequest } from '../../api'
import { ApiError } from '../../lib/http'

/** The query key of the person's pending plans; deciding a plan reads it again. */
export const PENDING_PLANS = ['plans', 'pending'] as const

/** The person's plans waiting for a decision, read again every 30 seconds for the sidebar count. */
export function usePendingPlans() {
  return useQuery({
    queryKey: PENDING_PLANS,
    queryFn: async () => (await listPlans({ throwOnError: true })).data ?? [],
    refetchInterval: 30_000,
  })
}

/** The query key of the requests from apps waiting for the person; deciding one reads it again. */
export const WAITING_REQUESTS = ['approval-requests', 'waiting'] as const

/**
 * The requests from apps waiting for the person, oldest first, read again
 * every 30 seconds like plans. With the server's switch off the list answers
 * 404: that reads as none, and is not asked again until the page reloads.
 */
export function useWaitingRequests() {
  return useQuery({
    queryKey: WAITING_REQUESTS,
    queryFn: async (): Promise<ApprovalRequest[] | null> => {
      try {
        return (await listApprovalRequests({ throwOnError: true })).data ?? []
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) return null
        throw e
      }
    },
    refetchInterval: (q) => (q.state.data === null ? false : 30_000),
    select: (d) => [...(d ?? [])].sort((a, b) => Date.parse(a.createdAt) - Date.parse(b.createdAt)),
  })
}

/** One request from an app, as its own page shows it. */
export function useApprovalRequest(id: string) {
  return useQuery({
    queryKey: ['approval-requests', id],
    queryFn: async () => (await getApprovalRequest({ path: { id }, throwOnError: true })).data,
  })
}

/** Approve or turn down the step of a request that waits for the person, with an optional comment. */
export function useDecideRequest() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, decision, comment }: { id: string; decision: 'approve' | 'decline'; comment: string }) =>
      (await decideApprovalRequest({ path: { id }, body: { decision, comment }, throwOnError: true })).data,
    onSettled: () => qc.invalidateQueries({ queryKey: WAITING_REQUESTS }),
  })
}

/** How many plans and requests from apps wait for the person; 0 while unknown. */
export function usePendingCount(): number {
  return (usePendingPlans().data?.length ?? 0) + (useWaitingRequests().data?.length ?? 0)
}

/** The query key of the plans the person decided lately; deciding a plan reads it again. */
export const DECIDED_PLANS = ['plans', 'decided'] as const

/** The plans the person decided in the last 30 days, the newest decision first. */
export function useDecidedPlans() {
  return useQuery({
    queryKey: DECIDED_PLANS,
    queryFn: async () => (await listPlans({ query: { state: 'decided' }, throwOnError: true })).data ?? [],
  })
}
