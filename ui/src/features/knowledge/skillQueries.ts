import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { getSkill, listSkills, setSkillOff, type SkillList } from '../../api'

const keys = {
  skills: ['skills'] as const,
  skill: (path: string) => ['skills', path] as const,
}

/** The person's skills, as the chat's agent finds them in their home. */
export function useSkills() {
  return useQuery({
    queryKey: keys.skills,
    retry: false,
    queryFn: async () => (await listSkills({ throwOnError: true })).data?.skills ?? [],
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
      qc.setQueryData<SkillList['skills']>(keys.skills, (list) => list?.map((s) => (s.path === path ? { ...s, off } : s)))
      void qc.invalidateQueries({ queryKey: keys.skills })
    },
  })
}
