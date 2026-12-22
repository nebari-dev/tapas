import { MessagesSquare } from 'lucide-react'
import { Link } from 'react-router'
import { useTalksOn } from './queries'

/** The way into Talks from the new-chat screen, shown only where an admin turned talks on (talks.enabled). */
export function TalksEntry() {
  const on = useTalksOn()
  if (!on) return null
  return (
    <p className="chat-talks">
      <MessagesSquare size={16} aria-hidden="true" />
      <span>
        <Link to="/talks">Talk it through with someone</Link>, with an AI facilitator who ends on next steps you both accept
      </span>
    </p>
  )
}
