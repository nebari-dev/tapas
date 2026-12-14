import { AdminAI } from './admin/AdminAI'
import { AdminAgents } from './admin/AdminAgents'
import { AdminApps } from './admin/AdminApps'
import { AdminConnectors } from './admin/AdminConnectors'
import { AdminPolicies } from './admin/AdminPolicies'
import { Backups } from './admin/Backups'
import { Storage } from './admin/Storage'
import { Usage } from './admin/Usage'
import { AgentAccess } from './AgentAccess'
import { AgentSettings } from './AgentSettings'
import { Memories } from './Memories'
import { SettingsPage } from './SettingsPage'

/**
 * The settings pages that hold more than one part. Each part is a page of
 * its own, shown here as a titled section (SettingsPage with a title).
 */

/** Settings, Your agent: the model your coding agents use, whether they act for you, and what they remember about you. */
export function YourAgent() {
  return (
    <SettingsPage label="Your agent" intro="The model your coding agents use, whether they may act for you, and what they remember about you.">
      <AgentSettings />
      <AgentAccess />
      <Memories />
    </SettingsPage>
  )
}

/** Settings, AI (platform admins): the models every AI feature uses, and what coding agents may do without asking. */
export function PlatformAI() {
  return (
    <SettingsPage label="AI" intro="The model every AI feature uses, and what coding agents may do without asking.">
      <AdminAI />
      <AdminAgents />
    </SettingsPage>
  )
}

/** Settings, Connectors (platform admins): the services agents may reach, and the rules each call is checked against. */
export function PlatformConnectors() {
  return (
    <SettingsPage label="Connectors" intro="The services agents may reach, and the rules every call they make is checked against.">
      <AdminConnectors />
      <AdminPolicies />
    </SettingsPage>
  )
}

/** Settings, Apps (platform admins): who uses the platform, and every app on it. */
export function PlatformApps() {
  return (
    <SettingsPage label="Apps" intro="Who uses this install, and every app on it.">
      <Usage />
      <AdminApps />
    </SettingsPage>
  )
}

/** Settings, Data (platform admins): where people's files are, and the backups. */
export function PlatformData() {
  return (
    <SettingsPage label="Data" intro="Where people's files are kept, and the backups of them and of the database.">
      <Storage />
      <Backups />
    </SettingsPage>
  )
}
