// Home: the person's first page, as blocks on a grid. Everyone starts with
// the standard arrangement: the greeting, today, new updates and recent
// apps. A person arranges their own: they move and resize the blocks, set
// each one, add others (an app of theirs running in the page, their
// workflows, shortcuts, a note, a box to ask pi) and remove what they do not
// want. The arrangement is theirs alone, kept by the gateway (GET /api/home),
// and Reset brings the standard one back.
import { LayoutDashboard, RotateCcw } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { useStartChatInBackground } from '../chat/queries'
import { blockType } from './blockTypes'
import { BlockBody } from './blocks'
import { ChatSetup } from './ChatSetup'
import { AddBlock, BlockSettings, EditBar } from './Editor'
import { Grid } from './grid/Grid'
import { compact, remove } from './grid/layout'
import { addable, fromSaved, type HomeBlock, sameLayout, standardLayout, toSaved, withNew } from './layout'
import { useHome, useResetHome, useSaveHome } from './queries'
import { nextHeroChange } from './scene'
import { useUpdates } from './Updates'

/**
 * The time Home is drawn for. It moves on when the header's part of the day
 * does (noon, 6 PM, midnight), so a page left open greets the afternoon and
 * shows the new day without a reload.
 */
function useNow(): Date {
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    // A timer that fires a moment early would land on the same part of the day and never fire again.
    const wait = Math.max(nextHeroChange(now).getTime() - Date.now(), 0) + 1000
    const timer = window.setTimeout(() => setNow(new Date()), wait)
    return () => window.clearTimeout(timer)
  }, [now])
  return now
}

const FREE = { minW: 1, minH: 1 }
const nameOf = (b: HomeBlock) => blockType(b.type)?.name ?? 'Block'
const limitsOf = (b: HomeBlock) => blockType(b.type)?.limits ?? FREE

/** The layout being arranged, with every step taken, so each can be taken back. */
interface Draft {
  steps: HomeBlock[][]
  at: number
}

export function Home() {
  // A stopped chat app starts now, so pi is ready and the conversations list.
  useStartChatInBackground(true)
  const now = useNow()
  const home = useHome()
  const save = useSaveHome()
  const reset = useResetHome()
  const saved = useMemo(() => (home.data?.layout ? fromSaved(home.data.layout) : standardLayout()), [home.data])

  const [draft, setDraft] = useState<Draft>()
  const [stacked, setStacked] = useState(false)
  const [adding, setAdding] = useState(false)
  const [setting, setSetting] = useState<string>()
  const [fresh, setFresh] = useState<string>()
  const [asking, setAsking] = useState(false)
  const customize = useRef<HTMLButtonElement>(null)
  // The block whose settings last made a step, while its dialog stays open.
  const settingStep = useRef<string | undefined>(undefined)

  const editing = draft !== undefined && !stacked
  const blocks = draft ? draft.steps[draft.at] : saved
  // With nothing waiting, New updates is left out and the blocks under it rise, as the section always has been.
  // While Home is arranged it keeps its place, so it can be moved and set.
  const quiet = useUpdates().length === 0
  const drawn = useMemo(() => (editing || !quiet ? blocks : compact(blocks.filter((b) => b.type !== 'updates'))), [blocks, editing, quiet])
  const change = useCallback((next: HomeBlock[]) => setDraft((d) => d && { steps: [...d.steps.slice(0, d.at + 1), next], at: d.at + 1 }), [])
  // Typing in a block's settings is one step, however many letters it took.
  const amend = useCallback((next: HomeBlock[]) => setDraft((d) => d && { steps: [...d.steps.slice(0, d.at), next], at: d.at }), [])
  const leave = () => {
    setDraft(undefined)
    setAdding(false)
    setSetting(undefined)
    setFresh(undefined)
    save.reset()
    reset.reset()
  }

  const canUndo = !!draft && draft.at > 0
  const canRedo = !!draft && draft.at < draft.steps.length - 1
  const undo = useCallback(() => setDraft((d) => d && { ...d, at: Math.max(0, d.at - 1) }), [])
  const redo = useCallback(() => setDraft((d) => d && { ...d, at: Math.min(d.steps.length - 1, d.at + 1) }), [])
  const overlay = adding || setting !== undefined || asking
  useEffect(() => {
    if (!editing || overlay) return
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.key.toLowerCase() !== 'z') return
      const el = e.target as HTMLElement | null
      if (el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.isContentEditable)) return
      e.preventDefault()
      if (e.shiftKey) redo()
      else undo()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [editing, overlay, undo, redo])

  // Nothing is drawn until the layout is known, so the standard one never flashes before a person's own.
  if (home.isPending) return <div className="home" aria-busy="true" />

  const custom = home.data?.custom === true
  const inSettings = blocks.find((b) => b.id === setting)
  const def = inSettings && blockType(inSettings.type)
  return (
    <div className={`home${editing ? ' arranging' : ''}`}>
      {editing && (
        <EditBar
          canUndo={canUndo}
          canRedo={canRedo}
          canAdd={addable(blocks).length > 0}
          custom={custom}
          changed={!sameLayout(blocks, saved)}
          saving={save.isPending}
          error={save.isError ? save.error : undefined}
          onUndo={undo}
          onRedo={redo}
          onAdd={() => setAdding(true)}
          onReset={() => setAsking(true)}
          onCancel={leave}
          onSave={() => save.mutate(toSaved(blocks), { onSuccess: leave })}
        />
      )}
      {!editing && <ChatSetup />}
      <Grid
        blocks={drawn}
        editing={editing}
        nameOf={nameOf}
        limitsOf={limitsOf}
        fresh={fresh}
        onStacked={setStacked}
        onChange={change}
        onSettings={setSetting}
        onRemove={(id) => change(remove(blocks, id))}
        render={(block) => <BlockBody block={block} now={now} embed={home.data?.embedApps === true} editing={editing} />}
      />
      {!editing && !stacked && (
        <footer className="home-tools">
          <Button ref={customize} size="sm" variant="ghost" icon={LayoutDashboard} onClick={() => setDraft({ steps: [saved], at: 0 })}>
            Customize
          </Button>
        </footer>
      )}
      {editing && adding && (
        <AddBlock
          types={addable(blocks)}
          onClose={() => setAdding(false)}
          onAdd={(type) => {
            const next = withNew(blocks, type)
            setAdding(false)
            if (!next) return
            change(next.blocks)
            setFresh(next.id)
          }}
        />
      )}
      {editing && inSettings && def && (
        <BlockSettings
          def={def}
          settings={inSettings.settings}
          onClose={() => {
            setSetting(undefined)
            settingStep.current = undefined
          }}
          onChange={(settings) => {
            const next = blocks.map((b) => (b.id === inSettings.id ? { ...b, settings } : b))
            // The first change in an open dialog is a new step; the rest amend it.
            if (settingStep.current === inSettings.id) amend(next)
            else change(next)
            settingStep.current = inSettings.id
          }}
        />
      )}
      {asking && (
        <Confirm
          title="Reset Home to the default?"
          body="Your arrangement is removed and the standard Home comes back. Your apps, workflows and files are not touched."
          confirm="Reset"
          icon={RotateCcw}
          danger
          busy={reset.isPending}
          error={reset.isError ? reset.error : undefined}
          onConfirm={() =>
            reset.mutate(undefined, {
              onSuccess: () => {
                setAsking(false)
                leave()
              },
            })
          }
          onCancel={() => {
            setAsking(false)
            reset.reset()
          }}
        />
      )}
    </div>
  )
}

export default Home
