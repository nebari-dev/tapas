// The blocks Home can hold: what each is called, how big it starts and how
// small it may be made, its settings and what they start as. blocks.tsx
// draws them. A layout (layout.ts) names a block's type and keeps its
// settings as the person set them; settingsOf reads them back, so a setting
// that is missing or no longer makes sense is the default again.
import { AppWindow, CalendarDays, Bell, LayoutGrid, type LucideIcon, MessageSquare, Sparkles, StickyNote, Workflow, Zap } from 'lucide-react'
import type { Limits } from './grid/layout'
import { SCENE_NAMES } from './scene'

export type SettingValue = string | number | boolean
export type Settings = Record<string, SettingValue>

interface FieldBase {
  key: string
  label: string
  /** A line under the field. */
  hint?: string
  /** The field shows only while another has this value. */
  when?: { key: string; is: SettingValue }
}

export type Field =
  | (FieldBase & { kind: 'switch' })
  | (FieldBase & { kind: 'choice'; options: { value: string; label: string }[] })
  | (FieldBase & { kind: 'number'; min: number; max: number })
  | (FieldBase & { kind: 'text'; max: number; placeholder?: string })
  | (FieldBase & { kind: 'longtext'; max: number; placeholder?: string })
  /** One of the person's apps, or one shared with them, by name. */
  | (FieldBase & { kind: 'app' })

export interface BlockType {
  type: string
  name: string
  /** What the block shows, in the list a person adds one from. */
  about: string
  icon: LucideIcon
  /** How big a new one is, in columns and rows. */
  size: { w: number; h: number }
  limits: Limits
  defaults: Settings
  fields: Field[]
  /** Whether Home may hold more than one. */
  many?: boolean
}

export const BLOCK_TYPES: BlockType[] = [
  {
    type: 'hero',
    name: 'Greeting',
    about: 'The date, a greeting by name, a line on your day and a drawing for the time of day.',
    icon: Sparkles,
    size: { w: 12, h: 7 },
    limits: { minW: 5, minH: 4, maxH: 10 },
    defaults: { greeting: '', name: true, graphic: 'auto', scene: 'city', image: '', animate: true, date: true, summary: true },
    fields: [
      { key: 'greeting', label: 'Greeting', kind: 'text', max: 60, placeholder: 'Good morning', hint: 'Leave it empty for a greeting by the time of day.' },
      { key: 'name', label: 'Add your first name', kind: 'switch' },
      {
        key: 'graphic',
        label: 'Graphic',
        kind: 'choice',
        options: [
          { value: 'auto', label: 'A drawing for the time of day' },
          { value: 'scene', label: 'One drawing, always' },
          { value: 'image', label: 'An image from your files' },
          { value: 'none', label: 'None' },
        ],
      },
      { key: 'scene', label: 'Drawing', kind: 'choice', options: SCENE_NAMES.map((value) => ({ value, label: value[0].toUpperCase() + value.slice(1) })), when: { key: 'graphic', is: 'scene' } },
      {
        key: 'image',
        label: 'Image',
        kind: 'text',
        max: 400,
        placeholder: 'pictures/team.png',
        hint: 'The path of a PNG, JPEG, GIF, WebP or SVG file in your home folder.',
        when: { key: 'graphic', is: 'image' },
      },
      { key: 'animate', label: 'Animate', kind: 'switch', hint: 'The drawing paints in and the greeting rises when Home opens.' },
      { key: 'date', label: 'Show the date', kind: 'switch' },
      { key: 'summary', label: 'Show the line on your day', kind: 'switch', hint: 'What waits on you and what runs next.' },
    ],
  },
  {
    type: 'today',
    name: 'Today',
    about: "Today's workflow runs and meetings, in order, with what each one is about.",
    icon: CalendarDays,
    size: { w: 12, h: 11 },
    limits: { minW: 4, minH: 6 },
    defaults: { title: 'Today', showTitle: true, content: 'both', layout: 'split', week: true },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      {
        key: 'content',
        label: 'Show',
        kind: 'choice',
        options: [
          { value: 'both', label: 'Workflows and calendar events' },
          { value: 'events', label: 'Calendar events' },
          { value: 'workflows', label: 'Workflows' },
        ],
      },
      {
        key: 'layout',
        label: 'Layout',
        kind: 'choice',
        options: [
          { value: 'split', label: 'List and details side by side' },
          { value: 'stacked', label: 'Details under the list' },
          { value: 'list', label: 'List only' },
        ],
      },
      { key: 'week', label: 'Show this week', kind: 'switch', hint: 'The strip of weekdays beside the title.' },
    ],
  },
  {
    type: 'updates',
    name: 'New updates',
    about: 'What waits on you: approvals, apps that failed and workflows whose last run failed.',
    icon: Bell,
    size: { w: 12, h: 4 },
    limits: { minW: 3, minH: 3 },
    defaults: { title: 'New updates', showTitle: true, count: 3, columns: 3 },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      { key: 'count', label: 'Updates shown', kind: 'number', min: 1, max: 12 },
      { key: 'columns', label: 'Side by side', kind: 'number', min: 1, max: 4 },
    ],
  },
  {
    type: 'recent-apps',
    name: 'Recent apps',
    about: 'Your apps, the running ones first, then the most recently used.',
    icon: LayoutGrid,
    size: { w: 12, h: 6 },
    limits: { minW: 3, minH: 5 },
    defaults: { title: 'Recent apps', showTitle: true, show: 'all', perRow: 3, rows: 1 },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      {
        key: 'show',
        label: 'Show',
        kind: 'choice',
        options: [
          { value: 'all', label: 'All apps' },
          { value: 'running', label: 'Running ones' },
        ],
      },
      { key: 'perRow', label: 'Cards per row', kind: 'number', min: 1, max: 6 },
      { key: 'rows', label: 'Rows', kind: 'number', min: 1, max: 4 },
    ],
  },
  {
    type: 'app',
    name: 'App',
    about: 'One of your apps, running inside Home.',
    icon: AppWindow,
    size: { w: 6, h: 10 },
    limits: { minW: 3, minH: 5 },
    defaults: { app: '', title: '', showTitle: true, refresh: 'never' },
    fields: [
      { key: 'app', label: 'App', kind: 'app' },
      { key: 'title', label: 'Title', kind: 'text', max: 60, hint: "Leave it empty for the app's name." },
      { key: 'showTitle', label: 'Show the title', kind: 'switch', hint: 'The bar over the app, with a link that opens it in a new tab.' },
      {
        key: 'refresh',
        label: 'Reload',
        kind: 'choice',
        options: [
          { value: 'never', label: 'Never' },
          { value: '1', label: 'Every minute' },
          { value: '5', label: 'Every 5 minutes' },
          { value: '15', label: 'Every 15 minutes' },
        ],
        hint: 'For an app that shows figures and does not update itself. What you typed into it is lost at each reload.',
      },
    ],
    many: true,
  },
  {
    type: 'workflows',
    name: 'Workflows',
    about: 'Your workflows, with when each runs and whether its last run failed.',
    icon: Workflow,
    size: { w: 6, h: 7 },
    limits: { minW: 3, minH: 4 },
    defaults: { title: 'Workflows', showTitle: true, show: 'all', count: 5 },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      {
        key: 'show',
        label: 'Show',
        kind: 'choice',
        options: [
          { value: 'all', label: 'All workflows' },
          { value: 'scheduled', label: 'Scheduled ones' },
          { value: 'failed', label: 'Ones that need a look' },
        ],
      },
      { key: 'count', label: 'Workflows shown', kind: 'number', min: 1, max: 20 },
    ],
  },
  {
    type: 'ask',
    name: 'Ask pi',
    about: 'A box to start a chat with pi from Home.',
    icon: MessageSquare,
    size: { w: 6, h: 4 },
    limits: { minW: 3, minH: 3, maxH: 8 },
    defaults: { title: 'Ask pi', showTitle: true, placeholder: 'What do you want to build or know?' },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      { key: 'placeholder', label: 'Hint in the box', kind: 'text', max: 120 },
    ],
  },
  {
    type: 'shortcuts',
    name: 'Shortcuts',
    about: 'Buttons to the things you start most: a new app, a new workflow, a chat, your files.',
    icon: Zap,
    size: { w: 6, h: 4 },
    limits: { minW: 2, minH: 2, maxH: 8 },
    defaults: { title: 'Shortcuts', showTitle: true, newApp: true, newWorkflow: true, chat: true, files: true, approvals: false, terminal: false },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      { key: 'newApp', label: 'New app', kind: 'switch' },
      { key: 'newWorkflow', label: 'New workflow', kind: 'switch' },
      { key: 'chat', label: 'New chat', kind: 'switch' },
      { key: 'files', label: 'Files', kind: 'switch' },
      { key: 'approvals', label: 'Approvals', kind: 'switch' },
      { key: 'terminal', label: 'Terminal', kind: 'switch' },
    ],
    many: true,
  },
  {
    type: 'note',
    name: 'Note',
    about: 'A few lines of your own: a reminder, a link list, the name of the week.',
    icon: StickyNote,
    size: { w: 4, h: 4 },
    limits: { minW: 2, minH: 2 },
    defaults: { title: 'Note', showTitle: true, text: '', size: 'normal' },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      { key: 'text', label: 'Text', kind: 'longtext', max: 1500, placeholder: 'Write anything. Addresses become links.' },
      {
        key: 'size',
        label: 'Text size',
        kind: 'choice',
        options: [
          { value: 'small', label: 'Small' },
          { value: 'normal', label: 'Normal' },
          { value: 'large', label: 'Large' },
        ],
      },
    ],
    many: true,
  },
]

const BY_TYPE = new Map(BLOCK_TYPES.map((t) => [t.type, t]))

export const blockType = (type: string): BlockType | undefined => BY_TYPE.get(type)

/** One field's value from what was stored, or its default when that is missing or makes no sense. */
function read(field: Field, stored: unknown, fallback: SettingValue): SettingValue {
  switch (field.kind) {
    case 'switch':
      return typeof stored === 'boolean' ? stored : fallback
    case 'number':
      return typeof stored === 'number' && Number.isFinite(stored) ? Math.min(field.max, Math.max(field.min, Math.round(stored))) : fallback
    case 'choice':
      return field.options.some((o) => o.value === stored) ? (stored as string) : fallback
    case 'text':
    case 'longtext':
      return typeof stored === 'string' ? stored.slice(0, field.max) : fallback
    case 'app':
      return typeof stored === 'string' ? stored.slice(0, 200) : fallback
  }
}

/** A block's settings as its type understands them: every field present and valid, and nothing else. */
export function settingsOf(def: BlockType, stored: unknown): Settings {
  const from = typeof stored === 'object' && stored !== null ? (stored as Record<string, unknown>) : {}
  return Object.fromEntries(def.fields.map((f) => [f.key, read(f, from[f.key], def.defaults[f.key])]))
}
