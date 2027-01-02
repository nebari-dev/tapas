import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, Power, RefreshCw, Trash2, Webhook } from 'lucide-react'
import { useId, useState } from 'react'
import { approveJobEventAddress, endJobEventOldSecrets, getJobEventAddress, removeJobEventAddress, setJobEventAddress, type JobDetail, type NewEventAddress } from '../../api'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { CodeBlock } from '../../components/CodeBlock'
import { Confirm } from '../../components/Confirm'
import { ago } from '../../lib/ago'
import { ApiError, problemText } from '../../lib/http'
import { isPaused, when } from '../jobs/format'

/**
 * On the page of an installed copy whose version starts on events: its
 * signed address, made, given a new secret, turned on or removed here, the
 * secret shown once. Hidden where events are off and for anyone but the owner (the
 * address route answers 404).
 */
export function EventAddress({ job }: { job: JobDetail }) {
  const titleId = useId()
  const key = ['jobs', job.name, 'event-address']
  const on = !!job.installed?.events
  const qc = useQueryClient()
  const path = { name: job.name }
  const view = useQuery({ queryKey: key, queryFn: async () => (await getJobEventAddress({ path, throwOnError: true })).data, enabled: on, retry: false })
  const [shown, setShown] = useState<NewEventAddress>()
  const [asking, setAsking] = useState<'make' | 'remove' | 'end'>()
  const reread = () => qc.invalidateQueries({ queryKey: key })
  const make = useMutation({
    mutationFn: async () => (await setJobEventAddress({ path, throwOnError: true })).data,
    onSuccess: (made) => {
      setShown(made)
      setAsking(undefined)
      void reread()
    },
  })
  const approve = useMutation({
    mutationFn: async (id: string) => (await approveJobEventAddress({ path, body: { id }, throwOnError: true })).data,
    onSuccess: () => void reread(),
  })
  const remove = useMutation({
    mutationFn: async () => {
      await removeJobEventAddress({ path, throwOnError: true })
    },
    onSuccess: () => {
      setShown(undefined)
      setAsking(undefined)
      void reread()
    },
  })
  const endOld = useMutation({
    mutationFn: async () => {
      await endJobEventOldSecrets({ path, throwOnError: true })
    },
    onSuccess: () => {
      // Its notice says how long the old secret works.
      setShown((s) => s && { ...s, notice: '' })
      setAsking(undefined)
      void reread()
    },
  })
  if (!on || (view.error instanceof ApiError && view.error.status === 404)) return null
  const address = view.data?.address ?? undefined
  const old = address?.oldSecretsUntil ?? []
  const error = (asking ? undefined : make.error) ?? approve.error ?? (view.isError ? view.error : undefined)
  return (
    <Card className="pad stack" role="region" aria-labelledby={titleId}>
      <h2 className="label" id={titleId}>
        Event address
      </h2>
      {view.isSuccess && !address && <p className="tight">Each event sent to this address starts a run. Make one, then give the address and secret to whatever sends the events.</p>}
      {shown && (
        <>
          <CodeBlock text={shown.url} label="Copy address" />
          <CodeBlock text={shown.secret} label="Copy secret" />
          {shown.notice && <p className="tight small">{shown.notice}</p>}
        </>
      )}
      {address && !shown && <CodeBlock text={address.url} label="Copy address" />}
      {address && !address.approved && <p className="tight">An API token made this address {ago(address.createdAt)}. It takes no events until you turn it on.</p>}
      {address?.approved && !isPaused(job) && !shown && <p className="tight muted small">Takes events. Made {ago(address.createdAt)}.</p>}
      {view.isSuccess && isPaused(job) && <p className="tight small">This workflow is paused: events start no runs until you press Resume. Their sender is told to try again later.</p>}
      {old.length > 0 && (
        <p className="tight small">
          {old.length === 1 ? 'The old secret still works, until' : `${old.length} old secrets still work, the last until`} {when(old[0], job.schedule?.timeZone)}.
        </p>
      )}
      {error !== undefined && <span className="errmsg">{problemText(error)}</span>}
      {view.isSuccess && (
        <div className="row wrap">
          {address && !address.approved && (
            <Button icon={Power} disabled={approve.isPending} onClick={() => approve.mutate(address.id)}>
              Turn on
            </Button>
          )}
          <Button icon={address ? RefreshCw : Webhook} disabled={make.isPending} onClick={() => (address ? setAsking('make') : make.mutate())}>
            {address ? (address.approved ? 'New secret' : 'Replace') : 'Make address'}
          </Button>
          {old.length > 0 && (
            <Button icon={KeyRound} onClick={() => setAsking('end')}>
              {old.length === 1 ? 'End old secret' : 'End old secrets'}
            </Button>
          )}
          {address && (
            <Button icon={Trash2} onClick={() => setAsking('remove')}>
              Remove
            </Button>
          )}
        </div>
      )}
      {asking === 'remove' && (
        <Confirm
          title="Remove the event address?"
          body="Events sent to it start no runs from then on. You can make a new address later, with a new secret."
          confirm="Remove address"
          cancel="Keep it"
          icon={Trash2}
          danger
          busy={remove.isPending}
          error={remove.error}
          onConfirm={() => remove.mutate()}
          onCancel={() => {
            remove.reset()
            setAsking(undefined)
          }}
        />
      )}
      {asking === 'end' && (
        <Confirm
          title={old.length > 1 ? 'End the old secrets?' : 'End the old secret?'}
          body="Events signed with anything but the newest secret are refused from now on. Do this when someone else got hold of an old one, or once the sender uses the new one."
          confirm={old.length > 1 ? 'End them now' : 'End it now'}
          cancel="Keep it"
          icon={KeyRound}
          danger
          busy={endOld.isPending}
          error={endOld.error}
          onConfirm={() => endOld.mutate()}
          onCancel={() => {
            endOld.reset()
            setAsking(undefined)
          }}
        />
      )}
      {asking === 'make' && address && (
        <Confirm
          title={address.approved ? 'Make a new secret?' : 'Replace the event address?'}
          body={
            address.approved
              ? 'The address stays and the old secret works for 24 more hours. Give the new secret to whatever sends the events before then. If someone else has the old one, end it here as soon as you have the new one.'
              : 'The address that waits is gone, and you get one of your own that works at once. Give it and its secret to whatever sends the events.'
          }
          confirm={address.approved ? 'Make new secret' : 'Replace address'}
          cancel="Keep it"
          icon={RefreshCw}
          busy={make.isPending}
          error={make.error}
          onConfirm={() => make.mutate()}
          onCancel={() => {
            make.reset()
            setAsking(undefined)
          }}
        />
      )}
    </Card>
  )
}
