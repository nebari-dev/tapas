import { Card } from './Card'
import { CodeBlock } from './CodeBlock'
import { brand, shortName } from '../lib/brand'

/** The one line a person pastes into a coding agent so it deploys the folder it works in. */
export function deployLine(): string {
  return `Deploy the app in this folder to ${shortName(brand().name)}. Follow ${window.location.origin}/llms.txt`
}

/** The deploy line in a card of its own, as New app shows it. */
export function AgentDeploy() {
  const line = deployLine()
  return (
    <Card className="pad agent-deploy">
      <h2 className="card-h">Deploy from your computer</h2>
      <p className="sub">Paste this into your coding agent in the app's folder.</p>
      <CodeBlock text={line} />
    </Card>
  )
}
