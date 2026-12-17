// A note on Home for a person who may chat but has no chat app yet: pi runs
// in an app of their own, and Home never creates it unasked. The button
// creates it now, so the first message does not wait for it, and the note
// follows it until it runs.
import { Link } from 'react-router'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { useAgentStatus } from '../ai/ai'
import { useChatApp, useChatStatus } from '../chat/queries'

export function ChatSetup() {
  const status = useChatStatus().data
  const agent = useAgentStatus().data
  const app = useChatApp()
  const { state } = app
  // With no model pi cannot answer: the chat says so and where to add one.
  if (!status?.enabled || agent?.mode === 'login') return null

  if (state.phase === 'checking' || state.phase === 'starting') {
    return (
      <Banner tone="info" className="home-chat-setup" title="Creating your chat app">
        This takes a minute the first time. You can start a chat now; your first message is sent once it runs.
      </Banner>
    )
  }
  if (state.phase === 'failed') {
    return (
      <Banner
        tone="err"
        className="home-chat-setup"
        title="Your chat app was not created"
        actions={
          <Button size="sm" onClick={() => void app.ensure({ create: true })}>
            Try again
          </Button>
        }
      >
        {state.message}
      </Banner>
    )
  }
  if (state.phase === 'ready') {
    return (
      <Banner
        tone="ok"
        className="home-chat-setup"
        title="Your chat app is ready"
        actions={
          <Link className="btn sm" to="/chat">
            Start a chat
          </Link>
        }
      />
    )
  }
  if (status.app) return null
  return (
    <Banner
      tone="info"
      className="home-chat-setup"
      title="Set up your chat"
      actions={
        <Button size="sm" variant="primary" onClick={() => void app.ensure({ create: true })}>
          Create chat app
        </Button>
      }
    >
      The chat runs in an app of your own. Create it now so it is ready when you ask.
    </Banner>
  )
}
