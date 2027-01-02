import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { answerQuestion, declineQuestion, getNoticeSettings, getQuestion, listJobState, listNotices, listQuestions, setNoticeSettings, type NoticeSettings, type PersonQuestion } from '../../api'

/** The query key of the questions waiting on the person; answering one reads them again. */
export const QUESTIONS = ['questions'] as const

/** The questions workflows asked the person that wait on them, oldest first, read again every 30 seconds. */
export function useQuestions() {
  return useQuery({
    queryKey: QUESTIONS,
    queryFn: async () => (await listQuestions({ throwOnError: true })).data.items ?? [],
    refetchInterval: 30_000,
  })
}

/** How many questions wait on the person; 0 while unknown. */
export function useQuestionCount(): number {
  return useQuestions().data?.length ?? 0
}

/** One question asked of the person, with the thread it is part of. */
export function useQuestionThread(id: string) {
  return useQuery({
    queryKey: [...QUESTIONS, id],
    queryFn: async () => (await getQuestion({ path: { id }, throwOnError: true })).data,
    enabled: id !== '',
  })
}

/** Answers (with text) or declines (without) a question; the lists are read again after. */
export function useReply(id: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (answer?: string): Promise<PersonQuestion> =>
      answer === undefined
        ? (await declineQuestion({ path: { id }, throwOnError: true })).data
        : (await answerQuestion({ path: { id }, body: { answer }, throwOnError: true })).data,
    onSuccess: () => qc.invalidateQueries({ queryKey: QUESTIONS }),
  })
}

/** What workflows told the person in the last 30 days, newest first. */
export function useNotices() {
  return useQuery({
    queryKey: ['notices'],
    queryFn: async () => (await listNotices({ throwOnError: true })).data.items ?? [],
    staleTime: 60_000,
  })
}

const NOTICE_SETTINGS = ['notices', 'settings'] as const

/** What the person lets the platform tell them, and where. */
export function useNoticeSettings() {
  return useQuery({
    queryKey: NOTICE_SETTINGS,
    queryFn: async () => (await getNoticeSettings({ throwOnError: true })).data,
  })
}

/** Saves those settings, all of them. */
export function useSetNoticeSettings() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (to: NoticeSettings) => (await setNoticeSettings({ body: { mail: to.mail, slackRuns: to.slackRuns }, throwOnError: true })).data,
    onSuccess: (now) => qc.setQueryData(NOTICE_SETTINGS, now),
  })
}

/** What a workflow of the person's keeps between its runs. */
export function useJobState(name: string, enabled = true) {
  return useQuery({
    queryKey: ['jobs', name, 'state'],
    queryFn: async () => (await listJobState({ path: { name }, throwOnError: true })).data.items ?? [],
    enabled,
  })
}
