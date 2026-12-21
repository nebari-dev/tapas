import { useQuery } from '@tanstack/react-query'
import { ApiError } from '../../lib/http'
import { workflowsApi, type WorkflowView as Workflow } from './api'

export const workflowKeys = {
  all: ['workflows'] as const,
  one: (id: string) => ['workflows', id] as const,
  version: (id: string, v: number) => ['workflows', id, 'versions', v] as const,
}

/** Published workflows; null while sharing is off on this install (the API answers 404). */
export function useWorkflows() {
  return useQuery({
    queryKey: workflowKeys.all,
    queryFn: async (): Promise<Workflow[] | null> => {
      try {
        return await workflowsApi.list()
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) return null
        throw err
      }
    },
  })
}

/** True once the server said sharing is on. */
export function useSharingOn(): boolean {
  return !!useWorkflows().data
}

export function useWorkflow(id: string) {
  return useQuery({
    queryKey: workflowKeys.one(id),
    enabled: id !== '',
    queryFn: () => workflowsApi.get(id),
  })
}

export function useWorkflowVersion(id: string, version: number | undefined) {
  return useQuery({
    queryKey: workflowKeys.version(id, version ?? 0),
    enabled: id !== '' && !!version,
    queryFn: () => workflowsApi.version(id, version ?? 0),
  })
}
