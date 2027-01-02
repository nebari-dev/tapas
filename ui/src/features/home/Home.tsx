// Home: the person's first page, as blocks on a grid. Everyone starts with
// the standard arrangement: today, new updates and recent apps. The greeting
// under an illustration (Hero.tsx) is not in it, but can be added as a block. A person arranges their own: they move and resize the blocks, set
// each one, add others (an app of theirs running in the page, their
// workflows, shortcuts, a note, a box to ask pi) and remove what they do not
// want. Home can have more than one page, each a grid of its own, shown as
// tabs; ?page= says which is open. The arrangement is theirs alone, kept by
// the gateway (GET /api/home), and Reset brings the standard one back.
import { LayoutDashboard, RotateCcw } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router'
import { Confirm } from '../../components/Confirm'
import { IconButton } from '../../components/IconButton'
import { useUnsavedGuard } from '../../lib/useUnsavedGuard'
import { useStartChatInBackground } from '../chat/queries'
import { isSettingsPath } from '../settings/sections'
import { blockType, settingsOf } from './blockTypes'
import { BlockBody } from './blocks'
import { ChatSetup } from './ChatSetup'
import { AddBlock, BlockSettings, EditBar, PageTabs } from './Editor'
import { Grid } from './grid/Grid'
import { COLUMNS, place, remove } from './grid/layout'
import { addable, type HomeBlock, type HomePage, pagesFromSaved, samePages, standardPages, toSaved, withCopy, withNew, withPage } from './layout'
import { useHome, useResetHome, useSaveHome } from './queries'
import { nextHeroChange } from './scene'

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

/** How a block is set to look, as a class on its cell. */
const classOf = (b: HomeBlock) => {
  const def = blockType(b.type)
  const card = def ? settingsOf(def, b.settings).card : 'none'
  return card === 'none' ? '' : `card-${card}`
}

/** The pages being arranged, with every step taken, so each can be taken back. */
interface Draft {
  steps: HomePage[][]
  at: number
}

/** The search parameter that says which page of Home is open; absent for the first. */
const PAGE = 'page'

/** Paths that keep Home, and what is being arranged on it: its own pages, and Settings, which opens over it. */
const keepsHome = (pathname: string) => pathname === '/' || isSettingsPath(pathname)

export function Home() {
  // A stopped chat app starts now, so pi is ready and the conversations list.
  useStartChatInBackground(true)
  const now = useNow()
  const home = useHome()
  const save = useSaveHome()
  const reset = useResetHome()
  const saved = useMemo(() => (home.data?.layout ? pagesFromSaved(home.data.layout) : standardPages()), [home.data])
  const [params, setParams] = useSearchParams()

  const [draft, setDraft] = useState<Draft>()
  const [stacked, setStacked] = useState(false)
  const [adding, setAdding] = useState(false)
  const [setting, setSetting] = useState<string>()
  const [fresh, setFresh] = useState<string>()
  const [asking, setAsking] = useState(false)
  // The block and setting that made the last step, so that typing in one setting is one step. Any other change clears it.
  const settingStep = useRef<string | undefined>(undefined)

  const editing = draft !== undefined && !stacked
  const pages = draft ? draft.steps[draft.at] : saved
  const changed = draft !== undefined && !samePages(pages, saved)
  // Also while the window is too narrow to arrange in: the draft is still there.
  useUnsavedGuard(changed, keepsHome)
  // A page that is gone (removed, or another person's link) opens the first.
  const page = pages.find((p) => p.id === params.get(PAGE)) ?? pages[0]
  const pageId = page.id
  const blocks = page.blocks
  const hrefOf = (id: string) => (id === pages[0].id ? '/' : `/?${PAGE}=${encodeURIComponent(id)}`)
  const open = (id: string) => {
    setSetting(undefined)
    setFresh(undefined)
    setParams(
      (now) => {
        const next = new URLSearchParams(now)
        if (id === pages[0].id) next.delete(PAGE)
        else next.set(PAGE, id)
        return next
      },
      { replace: true },
    )
  }
  /** A step: the pages as they are next. */
  const commit = useCallback((next: (pages: HomePage[]) => HomePage[]) => {
    settingStep.current = undefined
    setDraft((d) => d && { steps: [...d.steps.slice(0, d.at + 1), next(d.steps[d.at])], at: d.at + 1 })
  }, [])
  // Typing in one setting, or in a page's name, is one step, however many letters it took.
  const amend = useCallback((next: (pages: HomePage[]) => HomePage[]) => setDraft((d) => d && { steps: [...d.steps.slice(0, d.at), next(d.steps[d.at])], at: d.at }), [])
  const onPage = useCallback((next: HomeBlock[]) => (all: HomePage[]) => all.map((p) => (p.id === pageId ? { ...p, blocks: next } : p)), [pageId])
  const change = useCallback((next: HomeBlock[]) => commit(onPage(next)), [commit, onPage])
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
  const undo = useCallback(() => {
    settingStep.current = undefined
    setDraft((d) => d && { ...d, at: Math.max(0, d.at - 1) })
  }, [])
  const redo = useCallback(() => {
    settingStep.current = undefined
    setDraft((d) => d && { ...d, at: Math.min(d.steps.length - 1, d.at + 1) })
  }, [])
  // The settings panel is no overlay: the page stays in use beside it.
  const overlay = adding || asking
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
  const panel = editing && inSettings !== undefined && def !== undefined
  /** A change that is typed: a step of its own, or more of the last one while the same thing is typed in. */
  const typed = (step: string, next: (pages: HomePage[]) => HomePage[]) => {
    if (settingStep.current === step) amend(next)
    else commit(next)
    settingStep.current = step
  }
  const set = (key: string, next: HomeBlock[]) => typed(`${pageId}:${setting}:${key}`, onPage(next))
  const closePanel = () => {
    setSetting(undefined)
    // Back to the button that opened it.
    if (setting) document.querySelector<HTMLElement>(`[data-block="${CSS.escape(setting)}"] .home-cell-btn`)?.focus()
  }
  const drop = (id: string) => {
    if (id === setting) setSetting(undefined)
    change(remove(blocks, id))
  }
  const tabs = pages.length > 1 || editing
  return (
    <div className={`home${editing ? ' arranging' : ''}${panel ? ' with-panel' : ''}`}>
      {/* The greeting is the page's heading where it shows. */}
      {!blocks.some((b) => b.type === 'hero') && <h1 className="sr-only">Home</h1>}
      {editing && (
        <EditBar
          canUndo={canUndo}
          canRedo={canRedo}
          canAdd={addable(blocks).length > 0}
          custom={custom}
          changed={changed}
          saving={save.isPending}
          error={save.isError ? save.error : undefined}
          onUndo={undo}
          onRedo={redo}
          onAdd={() => setAdding(true)}
          onReset={() => setAsking(true)}
          onCancel={leave}
          onSave={() => save.mutate(toSaved(pages), { onSuccess: leave })}
        />
      )}
      {!editing && <ChatSetup />}
      {tabs && (
        <div className="home-top">
          <PageTabs
            pages={pages}
            current={pageId}
            editing={editing}
            hrefOf={hrefOf}
            onOpen={open}
            onRename={(name) => typed(`${pageId}:name`, (all) => all.map((p) => (p.id === pageId ? { ...p, name } : p)))}
            onRemove={() => {
              setSetting(undefined)
              commit((all) => all.filter((p) => p.id !== pageId))
            }}
            onAdd={() => {
              const next = withPage(pages)
              if (!next) return
              commit(() => next.pages)
              open(next.id)
            }}
          />
        </div>
      )}
      {/* Customize keeps one place whatever the page holds: the window's bottom right corner. Not when the layout could not be read: saving would replace one the person may have. */}
      {!editing && !stacked && !home.isError && (
        <IconButton icon={LayoutDashboard} label="Customize" className="home-customize" onClick={() => setDraft({ steps: [saved], at: 0 })} />
      )}
      <Grid
        blocks={blocks}
        editing={editing}
        nameOf={nameOf}
        limitsOf={limitsOf}
        classOf={classOf}
        fresh={fresh}
        selected={panel ? setting : undefined}
        onStacked={setStacked}
        onChange={change}
        onSettings={(id) => setSetting((was) => (was === id ? undefined : id))}
        onRemove={drop}
        render={(block) => <BlockBody block={block} now={now} embed={home.data?.embedApps === true} editing={editing} />}
      />
      {blocks.length === 0 && <p className="home-empty home-blank">{editing ? 'This page is empty. Add a block to it.' : 'This page is empty. Customize Home to add blocks to it.'}</p>}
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
      {panel && (
        <BlockSettings
          def={def}
          block={inSettings}
          onClose={closePanel}
          onChange={(settings, key) =>
            set(
              key,
              blocks.map((b) => (b.id === inSettings.id ? { ...b, settings } : b)),
            )
          }
          onSize={(size, key) => set(key, place(blocks, inSettings.id, { ...inSettings, ...size, x: Math.min(inSettings.x, COLUMNS - size.w) }, def.limits))}
          onDuplicate={
            withCopy(blocks, inSettings.id) &&
            (() => {
              const next = withCopy(blocks, inSettings.id)
              if (!next) return
              change(next.blocks)
              setFresh(next.id)
              setSetting(next.id)
            })
          }
          onRemove={() => drop(inSettings.id)}
        />
      )}
      {asking && (
        <Confirm
          title="Reset Home to the default?"
          body="Your arrangement, with every page of it, is removed and the standard Home comes back. Your apps, workflows and files are not touched."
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
