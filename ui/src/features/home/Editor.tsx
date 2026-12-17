// What a person arranges Home with, besides the grid itself: the bar over
// the page while they do, the list they add a block from, and a block's
// settings. Every change shows on the page behind at once; nothing is kept
// until Save.
import { Plus, Redo2, RotateCcw, Undo2 } from 'lucide-react'
import { useId } from 'react'
import { Button } from '../../components/Button'
import { Select } from '../../components/Select'
import { Switch } from '../../components/Switch'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '../../components/ui/dialog'
import { problemText } from '../../lib/http'
import { useShared, useWorkspaces } from '../../lib/queries'
import { type BlockType, type Field, type Settings, type SettingValue, settingsOf } from './blockTypes'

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
      ) : (
        <AppChoice id={id} value={String(value)} onChange={onChange} />
      )}
      {hint}
    </div>
  )
}

/** One block's settings. Each change is applied as it is made, so the block behind shows it. */
export function BlockSettings({ def, settings, onChange, onClose }: { def: BlockType; settings: Settings; onChange: (s: Settings) => void; onClose: () => void }) {
  const s = settingsOf(def, settings)
  const shown = def.fields.filter((f) => !f.when || s[f.when.key] === f.when.is)
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="home-settings">
        <DialogTitle className="home-dialog-title">{def.name}</DialogTitle>
        <DialogDescription className="home-dialog-about">{def.about}</DialogDescription>
        <div className="home-settings-fields">
          {shown.map((f) => (
            <FieldRow key={f.key} field={f} value={s[f.key]} onChange={(v) => onChange({ ...s, [f.key]: v })} />
          ))}
        </div>
        <div className="home-dialog-foot">
          <Button variant="primary" size="sm" onClick={onClose}>
            Done
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  )
}
