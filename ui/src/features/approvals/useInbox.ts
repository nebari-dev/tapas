import { useState } from 'react'
import type { ApprovalRequest, Plan } from '../../api'
import { usePendingPlans, useWaitingRequests } from './queries'

/**
 * The items to show: the waiting ones, and those decided in this page, kept
 * so the result stays on screen after they leave the list. waiting counts
 * the ones still to decide.
 */
function useKept<T extends { id: string; createdAt: string }>(all: T[], filter: (t: T) => boolean) {
  const [decided, setDecided] = useState<T[]>([])
  const pending = all.filter(filter)
  const kept = decided.filter((f) => filter(f) && !pending.some((p) => p.id === f.id))
  const onDecided = (t: T) => setDecided((d) => [...d.filter((x) => x.id !== t.id), t])
  const waiting = pending.filter((p) => !decided.some((x) => x.id === p.id)).length
  // Oldest first, as the list comes, so a decided card stays where it was.
  const items = [...pending, ...kept].sort((a, b) => Date.parse(a.createdAt) - Date.parse(b.createdAt))
  return { items, onDecided, waiting }
}

/** The plans to show, pending and decided in this page; see useKept. */
export function useInbox(filter: (p: Plan) => boolean = () => true) {
  const q = usePendingPlans()
  const { items: plans, onDecided, waiting } = useKept(q.data ?? [], filter)
  return { q, plans, onDecided, waiting }
}

/** The requests from apps to show, waiting and decided in this page; see useKept. */
export function useRequestInbox() {
  const q = useWaitingRequests()
  const { items: requests, onDecided, waiting } = useKept<ApprovalRequest>(q.data ?? [], () => true)
  return { q, requests, onDecided, waiting }
}
