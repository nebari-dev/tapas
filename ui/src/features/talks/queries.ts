import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { acceptTalkSteps, getTalk, listTalks, postTalkMessage, startTalk, type Talk } from '../../api'
import { ApiError } from '../../lib/http'

const TALKS = ['talks'] as const
const talkKey = (id: string) => ['talks', id] as const

/** The person's talks, read again every 30 seconds; a 404 means talks are off. */
export function useTalks() {
  return useQuery({
    queryKey: TALKS,
    queryFn: async () => (await listTalks({ throwOnError: true })).data.items ?? [],
    refetchInterval: (q) => (q.state.error instanceof ApiError && q.state.error.status === 404 ? false : 30_000),
  })
}

/** Whether talks are on: the list answered. */
export function useTalksOn(): boolean {
  return useTalks().isSuccess
}

/** One talk with its messages, read again every 5 seconds so the other person's words show. */
export function useTalk(id: string) {
  return useQuery({
    queryKey: talkKey(id),
    queryFn: async () => (await getTalk({ path: { id }, throwOnError: true })).data,
    refetchInterval: 5_000,
  })
}

export function useStartTalk() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: { invitee: string; topic: string }) => (await startTalk({ body, throwOnError: true })).data,
    onSuccess: () => qc.invalidateQueries({ queryKey: TALKS, exact: true }),
  })
}

export function usePostTalkMessage(id: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (text: string) => (await postTalkMessage({ path: { id }, body: { text }, throwOnError: true })).data,
    onSuccess: () => qc.invalidateQueries({ queryKey: talkKey(id) }),
  })
}

export function useAcceptTalkSteps(id: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (rev: number) => (await acceptTalkSteps({ path: { id }, body: { rev }, throwOnError: true })).data,
    onSuccess: (talk: Talk) => {
      qc.setQueryData(talkKey(id), (old: { talk: Talk } | undefined) => (old ? { ...old, talk } : old))
      void qc.invalidateQueries({ queryKey: TALKS, exact: true })
    },
  })
}
