// The menu of slash commands over the composer's text box (commands.ts).
// It opens when the message starts with /, filters as the name is typed,
// and lists the models after /model and a space. It works from the
// keyboard: the text box keeps focus and points at the chosen option
// (aria-activedescendant), Up and Down move, Enter or Tab picks, Escape
// closes. How many options there are is announced as they change.
import { useId, useState, type KeyboardEvent } from 'react'
import { usePromptInputController } from '@/components/ai-elements/prompt-input'
import { allCommands, matchCommands, matchModels, menuQuery, usePiCommands, type CommandContext } from './commands'

interface Option {
  key: string
  label: string
  hint?: string
  description?: string
  /** The composer's text once picked. */
  text: string
  /** Picking it sends text at once: it takes nothing more. */
  run: boolean
}

/**
 * The slash menu for the composer. run sends a text the menu completed
 * (a command that takes nothing more, or a model picked).
 */
export function useSlashMenu(ctx: CommandContext, run: (text: string) => void) {
  const { textInput } = usePromptInputController()
  const text = textInput.value
  const pi = usePiCommands()
  const id = useId()
  const [active, setActive] = useState(0)
  // The text the menu was closed at with Escape: it stays closed until the text changes.
  const [closedAt, setClosedAt] = useState<string>()
  const [seen, setSeen] = useState(text)
  if (seen !== text) {
    setSeen(text)
    setActive(0)
    if (closedAt !== undefined) setClosedAt(undefined)
  }

  const q = closedAt === text ? undefined : menuQuery(text, ctx)
  const options: Option[] = !q
    ? []
    : q.kind === 'commands'
      ? matchCommands(allCommands(ctx, pi), q.query).map((c) => ({
          key: c.name,
          label: `/${c.name}`,
          hint: c.hint,
          description: c.description,
          text: c.bare ? `/${c.name}` : `/${c.name} `,
          run: c.bare === true,
        }))
      : matchModels(ctx.models, q.query).map((m) => ({ key: m, label: m, text: `/model ${m}`, run: true }))
  const shown = options.length > 0
  const at = Math.min(active, Math.max(options.length - 1, 0))
  const optionId = (i: number) => `${id}-option-${i}`

  const pick = (o: Option) => {
    if (o.run) run(o.text)
    else textInput.setInput(o.text)
  }

  /** Handles a key for the menu; true when the menu took it. */
  const onKeyDown = (e: KeyboardEvent): boolean => {
    if (!shown || e.nativeEvent.isComposing) return false
    const take = () => {
      e.preventDefault()
      e.stopPropagation()
      return true
    }
    switch (e.key) {
      case 'ArrowDown':
        setActive((at + 1) % options.length)
        return take()
      case 'ArrowUp':
        setActive((at - 1 + options.length) % options.length)
        return take()
      case 'Escape':
        setClosedAt(text)
        return take()
      case 'Tab':
        if (e.shiftKey) return false
        pick(options[at])
        return take()
      case 'Enter':
        if (e.shiftKey) return false
        pick(options[at])
        return take()
      default:
        return false
    }
  }

  // A multi-line text box keeps its role: a textbox takes these too.
  const inputProps = {
    'aria-autocomplete': 'list' as const,
    'aria-controls': shown ? `${id}-list` : undefined,
    'aria-activedescendant': shown ? optionId(at) : undefined,
  }

  const label = q?.kind === 'models' ? 'Models' : 'Commands'
  const menu = (
    <>
      {shown && (
        <ul id={`${id}-list`} role="listbox" aria-label={label} className="slash-menu">
          {options.map((o, i) => (
            <li
              key={o.key}
              id={optionId(i)}
              role="option"
              aria-selected={i === at}
              className="slash-option"
              // The text box keeps focus.
              onMouseDown={(e) => e.preventDefault()}
              // Only a pointer that moves chooses: a menu opening under a resting one does not.
              onMouseMove={() => i !== at && setActive(i)}
              onClick={() => pick(o)}
            >
              <span className="slash-name">
                {o.label}
                {o.hint && <span className="slash-hint"> {o.hint}</span>}
              </span>
              {o.description && <span className="slash-description">{o.description}</span>}
            </li>
          ))}
        </ul>
      )}
      <span role="status" className="sr-only">
        {shown ? `${options.length} ${label.toLowerCase().slice(0, -1)}${options.length === 1 ? '' : 's'}. Up and Down to choose, Enter to pick.` : ''}
      </span>
    </>
  )
  return { menu, onKeyDown, inputProps }
}
