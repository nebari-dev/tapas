// The workflows Discover offers: a fixed list, each a prompt for the chat,
// which asks what it needs to know and builds the workflow with the person.
// Nothing here is made until the person sends the prompt, and any connector
// calls the workflow makes still wait for their approval.

export type PreviewKind = 'brief' | 'inbox' | 'recap' | 'meetings' | 'digest'

export interface DiscoverWorkflow {
  id: string
  title: string
  body: string
  /** When it runs unless the person asks for another time, as its card says it. */
  schedule: string
  preview: PreviewKind
  /** The preview's heading, where it is not the kind's own. */
  previewTitle?: string
  /** The accounts it reads, by connector catalog id; shown on a featured card. */
  connectors: string[]
  prompt: string
}

export interface DiscoverSection {
  title: string
  /** Drawn as large cards with a picture of the result. */
  featured?: boolean
  items: DiscoverWorkflow[]
}

/** Where "Describe a workflow" starts the chat; about is what the person searched for, if anything. */
export const describePrompt = (about = ''): string =>
  `Set up a workflow for me${about ? ` about "${about}"` : ''}. Ask me what it should do, what it needs to read, and when it should run.`

export const DISCOVER: DiscoverSection[] = [
  {
    title: 'Featured',
    featured: true,
    items: [
      {
        id: 'inbox-priorities',
        title: 'Inbox priorities',
        body: 'Sorts overnight email into Reply today, This week and FYI, with a draft reply ready for the urgent ones.',
        schedule: 'Every weekday at 8:00 AM',
        preview: 'inbox',
        connectors: ['google-gmail'],
        prompt:
          'Set up a workflow that runs every weekday at 8:00 AM. It reads the email that arrived in my Gmail overnight and sorts it into Reply today, This week and FYI, with a suggested reply for each urgent one. It saves the result to a file and never sends anything.',
      },
      {
        id: 'weekly-recap',
        title: 'Weekly recap',
        body: 'Pulls what you met about, decided and changed this week into one page you can share with your team.',
        schedule: 'Fridays at 4:00 PM',
        preview: 'recap',
        connectors: ['google-calendar', 'google-drive'],
        prompt:
          'Set up a workflow that runs every Friday at 4:00 PM. It reads my Google Calendar and Google Drive for the week and writes a one-page recap: what I met about, what was decided, and which documents changed.',
      },
    ],
  },
  {
    title: 'Meetings',
    items: [
      {
        id: 'meeting-prep',
        title: "Prep for this week's meetings",
        body: "One page per customer call this week: who's coming and open threads.",
        schedule: 'Mondays at 8:00 AM',
        preview: 'meetings',
        connectors: ['google-calendar', 'google-gmail'],
        prompt:
          "Set up a workflow that runs every Monday at 8:00 AM. For each customer call in my Google Calendar this week it writes one page: who is coming, and the open email threads with them in Gmail. Ask me how to tell a customer call from other meetings.",
      },
      {
        id: 'meeting-follow-ups',
        title: 'Meeting follow-ups',
        body: "Drafts recaps and action items from today's meetings for you to check.",
        schedule: 'Every weekday at 5:30 PM',
        preview: 'inbox',
        connectors: ['google-calendar', 'google-drive'],
        prompt:
          "Set up a workflow that runs every weekday at 5:30 PM. It takes today's meetings from my Google Calendar and their notes from Google Drive, and drafts a recap with action items for each. It saves the drafts for me to check and sends nothing.",
      },
      {
        id: 'tomorrow',
        title: 'Tomorrow at a glance',
        body: "Tomorrow's meetings and the one thing to read before each.",
        schedule: 'Every weekday at 6:00 PM',
        preview: 'meetings',
        connectors: ['google-calendar', 'google-drive'],
        prompt:
          "Set up a workflow that runs every weekday at 6:00 PM. It lists tomorrow's meetings from my Google Calendar, with the one document in Google Drive most worth reading before each.",
      },
    ],
  },
  {
    title: 'Docs & files',
    items: [
      {
        id: 'new-docs',
        title: 'New docs summary',
        body: 'A short summary of the docs added to the Drive folders you pick.',
        schedule: 'Every weekday at 9:00 AM',
        preview: 'digest',
        connectors: ['google-drive'],
        prompt:
          'Set up a workflow that runs every weekday at 9:00 AM and writes a short summary of each document added since the last run to the Google Drive folders I pick. Ask me which folders.',
      },
      {
        id: 'drive-digest',
        title: 'Weekly Drive digest',
        body: 'The docs your team changed last week, and what changed in each.',
        schedule: 'Mondays at 9:00 AM',
        preview: 'recap',
        connectors: ['google-drive'],
        prompt:
          'Set up a workflow that runs every Monday at 9:00 AM. It lists the Google Drive documents my team changed last week and says what changed in each. Ask me which folders to look in.',
      },
      {
        id: 'brand-check',
        title: 'Monthly brand check',
        body: "Checks last month's one-pagers against your brand guide.",
        schedule: 'Monthly on the 1st',
        preview: 'brief',
        previewTitle: 'Brand check',
        connectors: ['google-drive'],
        prompt:
          "Set up a workflow that runs on the 1st of each month. It checks last month's one-pagers in Google Drive against our brand guide and lists what to fix in each. Ask me where the one-pagers and the brand guide are.",
      },
    ],
  },
]
