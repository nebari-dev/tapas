import { Play, Plus } from 'lucide-react'
import { useNavigate } from 'react-router'
import type { JobView } from '../../api'
import { KindLogo } from '../../components/KindLogo'
import { PaletteAction, usePalette, type PaletteItem, type PaletteSection } from '../palette/Palette'
import { engineKind } from './format'
import type { JobPageState } from './JobDetail'
import { LastRunPill } from './JobsList'
import { useJobs } from './queries'

/** Run now presses the job page's own Run now, which asks for the job's inputs when it takes any. */
function RunNow({ job }: { job: JobView }) {
  const close = usePalette()
  const navigate = useNavigate()
  const open = () => {
    close()
    void navigate(`/jobs/${encodeURIComponent(job.name)}`, { state: { runNow: true } satisfies JobPageState })
  }
  return <PaletteAction icon={Play} label="Run now" onSelect={open} />
}

/** The user's jobs (Enter opens one; Run now is an action) and New job. */
export function useJobsPalette(): { section: PaletteSection; actions: PaletteItem[] } {
  const navigate = useNavigate()
  const jobs = useJobs().data ?? []
  return {
    section: {
      heading: 'Workflows',
      items: jobs.map((job) => ({
        id: `job:${job.name}`,
        label: job.displayName,
        keywords: [job.name, job.engine, job.source, job.command ?? ''],
        icon: <KindLogo kind={engineKind(job.engine)} />,
        meta: <LastRunPill job={job} />,
        run: () => void navigate(`/jobs/${encodeURIComponent(job.name)}`),
        actions: <RunNow job={job} />,
      })),
    },
    actions: [{ id: 'do:new-job', label: 'New job', keywords: ['create', 'schedule'], icon: <Plus size={16} />, run: () => void navigate('/jobs/new') }],
  }
}
