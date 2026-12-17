// What a person arranges Home with, besides the grid itself: the bar over
// the page while they do, the list they add a block from, and the panel at
// the right with a block's settings. Every change shows on the page at once;
// nothing is kept until Save.
import { Copy, FolderOpen, Plus, Redo2, RotateCcw, Trash2, Undo2, X } from 'lucide-react'
import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Button } from '../../components/Button'
import { Select } from '../../components/Select'
import { Switch } from '../../components/Switch'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '../../components/ui/dialog'
import { problemText } from '../../lib/http'
import { useShared, useWorkspaces } from '../../lib/queries'
import { HomePicker } from '../files/HomePicker'
import { useJobs } from '../jobs/queries'
import { COLUMNS } from './grid/layout'
import { type BlockType, COMMON_FIELDS, type Field, type Settings, type SettingValue, settingsOf } from './blockTypes'
import { type HomePage, MAX_PAGE_NAME, MAX_PAGES } from './layout'

export function EditBar(props: {
  canUndo: boolean
  canRedo: boolean
  canAdd: boolean
  custom: boolean
  changed: boolean
  saving: boolean
  error?: unknown
  onUndo: () => void
  onRedo: () => void
  onAdd: () => void
  onReset: () => void
  onCancel: () => void
  onSave: () => void
}) {
  return (
    <div className="home-editbar" role="toolbar" aria-label="Arrange Home">
      <div className="home-editbar-in">
        <span className="home-editbar-title">Arranging Home</span>
        <span className="home-editbar-hint">Drag a block to move it. Pull its edge to resize it.</span>
        <span className="home-editbar-gap" />
        {props.error !== undefined && <span className="errmsg">{problemText(props.error)}</span>}
        <button type="button" className="icon-btn" aria-label="Undo" title="Undo" disabled={!props.canUndo} onClick={props.onUndo}>
          <Undo2 size={16} aria-hidden="true" />
        </button>
        <button type="button" className="icon-btn" aria-label="Redo" title="Redo" disabled={!props.canRedo} onClick={props.onRedo}>
          <Redo2 size={16} aria-hidden="true" />
        </button>
        <Button size="sm" icon={Plus} disabled={!props.canAdd} onClick={props.onAdd}>
          Add block
        </Button>
        {(props.custom || props.changed) && (
          <Button size="sm" variant="ghost" icon={RotateCcw} onClick={props.onReset}>
            Reset to default
          </Button>
        )}
        <Button size="sm" variant="ghost" onClick={props.onCancel}>
          Cancel
        </Button>
        <Button size="sm" variant="primary" disabled={props.saving || !props.changed} onClick={props.onSave}>
          {props.saving ? 'Saving…' : 'Save'}
        </Button>
      </div>
    </div>
  )
}

/** The blocks a person may add, each with what it shows. */
export function AddBlock({ types, onAdd, onClose }: { types: BlockType[]; onAdd: (type: string) => void; onClose: () => void }) {
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="home-add">
        <DialogTitle className="home-dialog-title">Add a block</DialogTitle>
        <DialogDescription className="home-dialog-about">It is added under the others. Drag it where you want it.</DialogDescription>
        {types.length === 0 ? (
          <p className="home-empty">Home holds every block it can.</p>
        ) : (
          <ul className="home-add-list">
            {types.map(({ type, name, about, icon: Icon }) => (
              <li key={type}>
                <button type="button" className="home-add-item" onClick={() => onAdd(type)}>
                  <span className="home-add-icon" aria-hidden="true">
                    <Icon size={18} />
                  </span>
                  <span className="home-add-text">
                    <span className="home-add-name">{name}</span>
                    <span className="home-add-about">{about}</span>
                  </span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </DialogContent>
    </Dialog>
  )
}

/** The person's apps and the ones shared with them, to pick one for an app block. */
function AppChoice({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  const mine = (useWorkspaces().data ?? []).filter((a) => a.kind !== 'chat' && !a.previewOf)
  const shared = useShared().data?.items ?? []
  const known = mine.some((a) => a.name === value) || shared.some((a) => `${a.owner.id}/${a.name}` === value)
  return (
    <Select id={id} value={value} onValueChange={onChange}>
      <option value="">Choose an app</option>
      {!known && value !== '' && <option value={value}>{value} (not found)</option>}
      {mine.map((a) => (
        <option key={a.name} value={a.name}>
          {a.displayName || a.name}
        </option>
      ))}
      {shared.map((a) => (
        <option key={`${a.owner.id}/${a.name}`} value={`${a.owner.id}/${a.name}`}>
          {a.displayName || a.name} (shared with you)
        </option>
      ))}
    </Select>
  )
}

/** The person's workflows, to pick one for a block. */
function WorkflowChoice({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  const jobs = useJobs().data ?? []
  return (
    <Select id={id} value={value} onValueChange={onChange}>
      <option value="">Choose a workflow</option>
      {value !== '' && !jobs.some((j) => j.name === value) && <option value={value}>{value} (not found)</option>}
      {jobs.map((j) => (
        <option key={j.name} value={j.name}>
          {j.displayName || j.name}
        </option>
      ))}
    </Select>
  )
}

/** Some of the person's own apps, ticked; kept as their names joined by commas. */
function AppsChoice({ label, value, onChange }: { label: string; value: string; onChange: (v: string) => void }) {
  const mine = (useWorkspaces().data ?? []).filter((a) => a.kind !== 'chat' && !a.previewOf)
  const on = value.split(',').filter(Boolean)
  if (mine.length === 0) return <p className="hint">You have no apps yet.</p>
  return (
    <ul className="home-set-apps" aria-label={label}>
      {mine.map((a) => (
        <li key={a.name}>
          <label>
            <input type="checkbox" checked={on.includes(a.name)} onChange={(e) => onChange((e.target.checked ? [...on, a.name] : on.filter((n) => n !== a.name)).join(','))} />
            {a.displayName || a.name}
          </label>
        </li>
      ))}
    </ul>
  )
}

/** A path in the home folder: typed, or picked from the folder's tree. */
function FileChoice({ id, field, value, onChange }: { id: string; field: Extract<Field, { kind: 'file' }>; value: string; onChange: (v: string) => void }) {
  const [picking, setPicking] = useState(false)
  return (
    <div className="home-set-file">
      <input id={id} className="input" type="text" maxLength={400} placeholder={field.placeholder} value={value} onChange={(e) => onChange(e.target.value)} />
      <Button size="sm" icon={FolderOpen} onClick={() => setPicking(true)}>
        Choose
      </Button>
      {picking &&
        createPortal(
          <HomePicker
            extensions={field.extensions}
            acceptReason={field.folder ? '' : 'Home shows pictures of these kinds'}
            folders={field.folder}
            onChoose={(path) => {
              onChange(path)
              setPicking(false)
            }}
            onClose={() => setPicking(false)}
          />,
          document.body,
        )}
    </div>
  )
}

function FieldRow({ field, value, onChange }: { field: Field; value: SettingValue; onChange: (v: SettingValue) => void }) {
  const id = useId()
  const hint = field.hint && <span className="hint">{field.hint}</span>
  if (field.kind === 'switch') {
    return (
      <div className="field">
        <Switch label={field.label} checked={value === true} onChange={onChange} />
        {hint}
      </div>
    )
  }
  if (field.kind === 'apps') {
    return (
      <div className="field">
        <span className="home-set-label">{field.label}</span>
        <AppsChoice label={field.label} value={String(value)} onChange={onChange} />
        {hint}
      </div>
    )
  }
  return (
    <div className="field">
      <label htmlFor={id}>{field.label}</label>
      {field.kind === 'choice' ? (
        <Select id={id} value={String(value)} onValueChange={onChange}>
          {field.options.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </Select>
      ) : field.kind === 'number' ? (
        <input
          id={id}
          className="input home-set-number"
          type="number"
          inputMode="numeric"
          min={field.min}
          max={field.max}
          value={Number(value)}
          onChange={(e) => e.target.value !== '' && onChange(Math.min(field.max, Math.max(field.min, Math.round(Number(e.target.value)))))}
        />
      ) : field.kind === 'longtext' ? (
        <textarea id={id} className="input home-set-text" rows={6} maxLength={field.max} placeholder={field.placeholder} value={String(value)} onChange={(e) => onChange(e.target.value)} />
      ) : field.kind === 'text' ? (
        <input id={id} className="input" type="text" maxLength={field.max} placeholder={field.placeholder} value={String(value)} onChange={(e) => onChange(e.target.value)} />
      ) : field.kind === 'workflow' ? (
        <WorkflowChoice id={id} value={String(value)} onChange={onChange} />
      ) : field.kind === 'file' ? (
        <FileChoice id={id} field={field} value={String(value)} onChange={onChange} />
      ) : (
        <AppChoice id={id} value={String(value)} onChange={onChange} />
      )}
      {hint}
    </div>
  )
}

/**
 * Home's pages, as tabs. Reading Home, each is a link, and they show only
 * when there is more than one. Arranging it, the open page's tab is a field
 * to name it, with a button to remove it, and a page can be added.
 */
export function PageTabs({
  pages,
  current,
  editing,
  hrefOf,
  onOpen,
  onRename,
  onRemove,
  onAdd,
}: {
  pages: HomePage[]
  current: string
  editing: boolean
  hrefOf: (id: string) => string
  onOpen: (id: string) => void
  onRename: (name: string) => void
  onRemove: () => void
  onAdd: () => void
}) {
  return (
    <nav className="home-pages" aria-label="Home pages">
      <ul>
        {pages.map((p) => {
          const on = p.id === current
          return (
            <li key={p.id} className={on ? 'on' : undefined}>
              {editing && on ? (
                <>
                  <input className="home-page-name" aria-label="Page name" maxLength={MAX_PAGE_NAME} size={Math.max(p.name.length, 4)} value={p.name} onChange={(e) => onRename(e.target.value)} />
                  {pages.length > 1 && (
                    <button type="button" className="home-cell-btn danger" aria-label={`Remove the page ${p.name}`} title="Remove this page" onClick={onRemove}>
                      <Trash2 size={14} aria-hidden="true" />
                    </button>
                  )}
                </>
              ) : (
                <a
                  href={hrefOf(p.id)}
                  aria-current={on ? 'page' : undefined}
                  onClick={(e) => {
                    if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return
                    e.preventDefault()
                    onOpen(p.id)
                  }}
                >
                  {p.name}
                </a>
              )}
            </li>
          )
        })}
      </ul>
      {editing && (
        <Button size="sm" variant="ghost" icon={Plus} disabled={pages.length >= MAX_PAGES} onClick={onAdd}>
          Add page
        </Button>
      )}
    </nav>
  )
}

/** A part of the panel, under a heading of its own. */
function Part({ title, children }: { title: string; children: ReactNode }) {
  const id = useId()
  return (
    <section className="home-panel-part" aria-labelledby={id}>
      <h3 id={id} className="home-panel-h">
        {title}
      </h3>
      {children}
    </section>
  )
}

/** The most rows the panel offers for a block with no limit of its own. */
const TALLEST = 40

/**
 * One block's settings, in a panel at the right edge of the window. The page
 * stays in use beside it: a block can still be moved, and another block's
 * settings open in its place. Each change is applied as it is made, so the
 * block shows it. key says which setting changed, so that typing in one is
 * one step to undo.
 */
export function BlockSettings({
  def,
  block,
  onChange,
  onSize,
  onDuplicate,
  onRemove,
  onClose,
}: {
  def: BlockType
  block: { id: string; w: number; h: number; settings: Settings }
  onChange: (s: Settings, key: string) => void
  onSize: (size: { w: number; h: number }, key: string) => void
  /** Absent where Home may hold one block of this type, or holds all it can. */
  onDuplicate?: () => void
  onRemove: () => void
  onClose: () => void
}) {
  const s = settingsOf(def, block.settings)
  const shown = def.fields.filter((f) => !f.when || s[f.when.key] === f.when.is)
  const panel = useRef<HTMLElement>(null)
  // The panel takes the focus when it opens and when it turns to another block.
  useEffect(() => panel.current?.focus({ preventScroll: true }), [block.id])
  const Icon = def.icon
  const title = `${def.name} settings`
  return createPortal(
    <aside
      ref={panel}
      className="home-panel"
      aria-label={title}
      tabIndex={-1}
      onKeyDown={(e) => {
        if (e.key !== 'Escape' || e.defaultPrevented) return
        e.stopPropagation()
        onClose()
      }}
    >
      <header className="home-panel-head">
        <span className="home-add-icon" aria-hidden="true">
          <Icon size={18} />
        </span>
        <div className="home-panel-title">
          <h2>{def.name}</h2>
          <p>{def.about}</p>
        </div>
        <button type="button" className="icon-btn" aria-label="Close settings" title="Close" onClick={onClose}>
          <X size={16} aria-hidden="true" />
        </button>
      </header>
      {/* Keyed by the block, so a field never shows what was typed for another. */}
      <div className="home-panel-body" key={block.id}>
        <Part title="Settings">
          {shown.map((f) => (
            <FieldRow key={f.key} field={f} value={s[f.key]} onChange={(v) => onChange({ ...s, [f.key]: v }, f.key)} />
          ))}
        </Part>
        <Part title="Appearance">
          {COMMON_FIELDS.map((f) => (
            <FieldRow key={f.key} field={f} value={s[f.key]} onChange={(v) => onChange({ ...s, [f.key]: v }, f.key)} />
          ))}
        </Part>
        <Part title="Size">
          <div className="home-panel-pair">
            <FieldRow
              field={{ key: 'w', label: 'Width', kind: 'number', min: def.limits.minW, max: COLUMNS, hint: `Columns, of ${COLUMNS}` }}
              value={block.w}
              onChange={(v) => onSize({ w: Number(v), h: block.h }, 'w')}
            />
            <FieldRow
              field={{ key: 'h', label: 'Height', kind: 'number', min: def.limits.minH, max: def.limits.maxH ?? TALLEST, hint: 'Rows' }}
              value={block.h}
              onChange={(v) => onSize({ w: block.w, h: Number(v) }, 'h')}
            />
          </div>
        </Part>
        <Part title="Block">
          <div className="home-panel-acts">
            {onDuplicate && (
              <Button size="sm" icon={Copy} onClick={onDuplicate}>
                Duplicate
              </Button>
            )}
            <Button size="sm" variant="ghost" icon={Trash2} onClick={onRemove}>
              Remove
            </Button>
          </div>
        </Part>
      </div>
    </aside>,
    document.body,
  )
}
