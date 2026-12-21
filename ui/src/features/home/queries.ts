import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { getHome, resetHome, setHome, type HomeLayout } from '../../api'

export const homeKey = ['home'] as const

/**
 * The person's Home: the layout they saved, or none for the standard one.
 * Asked once: Home draws the standard layout when the answer does not come,
 * rather than wait on another try.
 */
export function useHome() {
  return useQuery({
    queryKey: homeKey,
    queryFn: async () => (await getHome({ throwOnError: true })).data,
    retry: false,
    staleTime: 60_000,
  })
}

export function useSaveHome() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (layout: HomeLayout) => (await setHome({ body: layout, throwOnError: true })).data,
    onSuccess: (view) => qc.setQueryData(homeKey, view),
  })
}

export function useResetHome() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      await resetHome({ throwOnError: true })
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: homeKey }),
  })
}
