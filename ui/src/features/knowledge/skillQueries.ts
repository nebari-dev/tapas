import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { getSkill, getSkillVersion, keepSkill, listSkills, removeSkill, restoreSkill, setSkillOff, type SkillList } from '../../api'

const keys = {
  skills: ['skills'] as const,
  skill: (path: string) => ['skills', path] as const,
}

/** The person's skills, as the chat's agent finds them in their home. */
export function useSkills() {
  return useQuery({
    queryKey: keys.skills,
    retry: false,
    queryFn: async () => {
      const d = (await listSkills({ throwOnError: true })).data
      return { skills: d?.skills ?? [], removed: d?.removed ?? [] }
    },
  })
}

/** One skill, with its text and the versions the person confirmed. */
export function useSkill(path: string) {
  return useQuery({
    queryKey: keys.skill(path),
    retry: false,
    queryFn: async () => (await getSkill({ query: { path }, throwOnError: true })).data,
  })
}

/** Turn a skill off or on: the list shows it at once, then every skill is read again. */
export function useSetSkillOff(path: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (off: boolean) => {
      await setSkillOff({ body: { path, off }, throwOnError: true })
    },
    onSuccess: (_, off) => {
      qc.setQueryData<{ skills: NonNullable<SkillList['skills']>; removed: NonNullable<SkillList['removed']> }>(keys.skills, (list) =>
        list ? { ...list, skills: list.skills.map((s) => (s.path === path ? { ...s, off } : s)) } : list,
      )
      void qc.invalidateQueries({ queryKey: keys.skills })
    },
  })
}

/** One version of a skill the person confirmed, read when they open it. */
export function useSkillVersion(path: string, version: number) {
  return useQuery({
    queryKey: [...keys.skill(path), 'version', version],
    retry: false,
    staleTime: Infinity,
    queryFn: async () => (await getSkillVersion({ query: { path, version }, throwOnError: true })).data,
  })
}

const CHANGES = {
  keep: (path: string) => keepSkill({ body: { path }, throwOnError: true }),
  remove: (path: string) => removeSkill({ body: { path }, throwOnError: true }),
  restore: (path: string, version?: number) => restoreSkill({ body: { path, version }, throwOnError: true }),
}

/** Keep, remove or put back a version of the skill at path; every skill is read again after. */
export function useSkillChange(path: string, change: keyof typeof CHANGES) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (version?: number) => (await CHANGES[change](path, version)).data,
    onSuccess: () => qc.invalidateQueries({ queryKey: keys.skills }),
  })
}
