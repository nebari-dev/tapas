// The blocks Home can hold: what each is called, how big it starts and how
// small it may be made, its settings and what they start as. blocks.tsx
// draws them. A layout (layout.ts) names a block's type and keeps its
// settings as the person set them; settingsOf reads them back, so a setting
// that is missing or no longer makes sense is the default again.
import { AppWindow, CalendarDays, Bell, FileChartColumn, FolderOpen, HardDrive, Image, LayoutGrid, Link2, type LucideIcon, MessageSquare, MessagesSquare, ShieldCheck, Sparkles, StickyNote, Workflow, Zap } from 'lucide-react'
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
  /** Some of the person's own apps, their names joined by commas. */
  | (FieldBase & { kind: 'apps' })
  /** One of the person's workflows, by name. */
  | (FieldBase & { kind: 'workflow' })
  /** A file of the person's home folder with one of these extensions (any, when none), or a folder: its path, typed or picked. */
  | (FieldBase & { kind: 'file'; extensions: string[]; folder?: boolean; placeholder?: string })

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

const IMAGES = ['.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg']
const FITS = [
  { value: 'cover', label: 'Fill the space, cropped' },
  { value: 'contain', label: 'Show all of it' },
]

/** What every block can be set to, whatever its type. */
export const COMMON_FIELDS: Field[] = [
  {
    key: 'card',
    label: 'Background',
    kind: 'choice',
    options: [
      { value: 'none', label: 'None' },
      { value: 'outline', label: 'Outlined' },
      { value: 'filled', label: 'Card' },
    ],
  },
]
const COMMON_DEFAULTS: Settings = { card: 'none' }

export const BLOCK_TYPES: BlockType[] = [
  {
    type: 'hero',
    name: 'Greeting',
    about: 'The date, a greeting by name, a line on your day and a drawing for the time of day.',
    icon: Sparkles,
    size: { w: 12, h: 7 },
    limits: { minW: 5, minH: 4, maxH: 10 },
    defaults: { greeting: '', name: true, graphic: 'auto', scene: 'city', image: '', fit: 'cover', animate: true, date: true, summary: true },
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
        kind: 'file',
        extensions: IMAGES,
        placeholder: 'pictures/team.png',
        hint: 'A PNG, JPEG, GIF, WebP or SVG file in your home folder.',
        when: { key: 'graphic', is: 'image' },
      },
      { key: 'fit', label: 'Image fit', kind: 'choice', options: FITS, when: { key: 'graphic', is: 'image' } },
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
    defaults: { title: 'Today', showTitle: true, content: 'both', declined: true, layout: 'split', week: true },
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
      { key: 'declined', label: 'Show meetings you declined', kind: 'switch' },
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
    defaults: { title: 'Recent apps', showTitle: true, show: 'all', shared: false, pinned: '', perRow: 3, rows: 1 },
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
      { key: 'shared', label: 'Include apps shared with you', kind: 'switch' },
      { key: 'pinned', label: 'Always show', kind: 'apps', hint: 'These come first, whenever they were last used.' },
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
    defaults: { app: '', title: '', showTitle: true, path: '', zoom: '100', refresh: 'never' },
    fields: [
      { key: 'app', label: 'App', kind: 'app' },
      { key: 'title', label: 'Title', kind: 'text', max: 60, hint: "Leave it empty for the app's name." },
      { key: 'showTitle', label: 'Show the title', kind: 'switch', hint: 'The bar over the app, with a link that opens it in a new tab. An app someone else shared always has it.' },
      { key: 'path', label: 'Opens at', kind: 'text', max: 200, placeholder: '/reports', hint: "A page of the app. Leave it empty for the app's first page." },
      {
        key: 'zoom',
        label: 'Zoom',
        kind: 'choice',
        options: ['50', '67', '75', '90', '100', '125'].map((value) => ({ value, label: `${value}%` })),
      },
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
  {
    type: 'chats',
    name: 'Recent chats',
    about: 'Your latest conversations with pi, to pick one up again.',
    icon: MessagesSquare,
    size: { w: 4, h: 6 },
    limits: { minW: 3, minH: 3 },
    defaults: { title: 'Recent chats', showTitle: true, count: 5 },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      { key: 'count', label: 'Chats shown', kind: 'number', min: 1, max: 15 },
    ],
  },
  {
    type: 'files',
    name: 'Files',
    about: 'A folder of your home, with the files changed last first.',
    icon: FolderOpen,
    size: { w: 4, h: 6 },
    limits: { minW: 3, minH: 3 },
    defaults: { title: 'Files', showTitle: true, folder: '', sort: 'recent', count: 6 },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      { key: 'folder', label: 'Folder', kind: 'file', extensions: [], folder: true, placeholder: 'reports', hint: 'Leave it empty for your home folder.' },
      {
        key: 'sort',
        label: 'Order',
        kind: 'choice',
        options: [
          { value: 'recent', label: 'Changed last first' },
          { value: 'name', label: 'By name' },
        ],
      },
      { key: 'count', label: 'Files shown', kind: 'number', min: 1, max: 20 },
    ],
    many: true,
  },
  {
    type: 'approvals',
    name: 'Approvals',
    about: 'What your agents ask to do, to approve or decline here.',
    icon: ShieldCheck,
    size: { w: 6, h: 8 },
    limits: { minW: 4, minH: 4 },
    defaults: { title: 'Approvals', showTitle: true, count: 3 },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      { key: 'count', label: 'Requests shown', kind: 'number', min: 1, max: 10 },
    ],
  },
  {
    type: 'workflow-result',
    name: 'Workflow result',
    about: "What one workflow's last run made: a report, a chart or a file.",
    icon: FileChartColumn,
    size: { w: 6, h: 10 },
    limits: { minW: 3, minH: 4 },
    defaults: { title: '', showTitle: true, workflow: '' },
    fields: [
      { key: 'workflow', label: 'Workflow', kind: 'workflow' },
      { key: 'title', label: 'Title', kind: 'text', max: 60, hint: "Leave it empty for the workflow's name." },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
    ],
    many: true,
  },
  {
    type: 'links',
    name: 'Links',
    about: 'The addresses you open most, as buttons.',
    icon: Link2,
    size: { w: 4, h: 4 },
    limits: { minW: 2, minH: 2 },
    defaults: { title: 'Links', showTitle: true, links: '' },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
      { key: 'links', label: 'Links', kind: 'longtext', max: 1500, placeholder: 'Wiki https://wiki.example.org', hint: 'One on each line: a name, then the address.' },
    ],
    many: true,
  },
  {
    type: 'image',
    name: 'Image',
    about: 'A picture from your home folder.',
    icon: Image,
    size: { w: 4, h: 6 },
    limits: { minW: 2, minH: 2 },
    defaults: { title: 'Image', showTitle: false, path: '', fit: 'cover', alt: '' },
    fields: [
      { key: 'path', label: 'Image', kind: 'file', extensions: IMAGES, placeholder: 'pictures/team.png', hint: 'A PNG, JPEG, GIF, WebP or SVG file in your home folder.' },
      { key: 'fit', label: 'Fit', kind: 'choice', options: FITS },
      { key: 'alt', label: 'What it shows', kind: 'text', max: 200, hint: 'Read aloud by a screen reader. Leave it empty for a picture that is only decoration.' },
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
    ],
    many: true,
  },
  {
    type: 'storage',
    name: 'Storage',
    about: 'How much of your home folder is used.',
    icon: HardDrive,
    size: { w: 4, h: 4 },
    limits: { minW: 3, minH: 3, maxH: 8 },
    defaults: { title: 'Storage', showTitle: true },
    fields: [
      { key: 'title', label: 'Title', kind: 'text', max: 60 },
      { key: 'showTitle', label: 'Show the title', kind: 'switch' },
    ],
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
    case 'workflow':
      return typeof stored === 'string' ? stored.slice(0, 200) : fallback
    case 'file':
      return typeof stored === 'string' ? stored.slice(0, 400) : fallback
    case 'apps':
      return typeof stored === 'string' ? stored.slice(0, 1000) : fallback
  }
}

/** A block's settings as its type understands them: every field present and valid, with those every block has, and nothing else. */
export function settingsOf(def: BlockType, stored: unknown): Settings {
  const from = typeof stored === 'object' && stored !== null ? (stored as Record<string, unknown>) : {}
  return Object.fromEntries([...def.fields, ...COMMON_FIELDS].map((f) => [f.key, read(f, from[f.key], def.defaults[f.key] ?? COMMON_DEFAULTS[f.key])]))
}
