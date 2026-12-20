import { EventsOn } from '../../wailsjs/runtime/runtime'
import { Overview, Accounts, WindowHidden } from '../../wailsjs/go/app/App'
import type { app } from '../../wailsjs/go/models'
import { err } from './fmt'
import { issueView } from './features'
import { createRefresher } from './refresher'

export type View = 'overview' | 'games' | 'mods' | 'accounts' | 'devices' | 'backup' | 'settings'

type Toast = { id: number; text: string; kind: 'info' | 'ok' | 'err' }

export const ui = $state({
  view: 'overview' as View,
  overview: null as app.Overview | null,
  accounts: null as app.AccountsView | null, // loaded while accounts are on
  toasts: [] as Toast[],
  tick: 0, // bumps on every backend "changed" event so views can refetch
  gamesAdded: 0, // bumps when games were added automatically
  focus: '', // id of a folder to scroll to and highlight on its page
  busy: null as app.Busy | null, // an account switch (or the like) running right now, and what it is at
})

let seq = 0
export function toast(text: string, kind: Toast['kind'] = 'info') {
  const id = ++seq
  ui.toasts.push({ id, text, kind })
  setTimeout(() => { ui.toasts = ui.toasts.filter(t => t.id !== id) }, kind === 'err' ? 7000 : 3500)
}

export function fail(e: unknown) { toast(err(e), 'err') }

/** Run an action, toast its error, and return whether it succeeded. */
export async function attempt<T>(fn: () => Promise<T>, okText?: string): Promise<boolean> {
  try {
    await fn()
    if (okText) toast(okText, 'ok')
    return true
  } catch (e) {
    fail(e)
    return false
  }
}

export async function refresh() {
  try {
    ui.overview = await Overview()
    ui.busy = ui.overview?.busy ?? null
  } catch { /* backend not ready yet */ }
  await refreshAccounts()
}

export async function refreshAccounts() {
  if (!ui.overview?.settings.accounts && !ui.accounts?.splits?.length) { ui.accounts = null; return }
  try { ui.accounts = await Accounts() } catch { /* backend not ready yet */ }
}

/** Opens the page that lists a folder with an issue, scrolled to it. */
export function showIssue(i: app.FolderIssue) {
  ui.view = issueView(i, ui.overview)
  ui.focus = i.id
}

/** An account's display name ("" when unknown). */
export function accountName(id: string | undefined): string {
  return ui.accounts?.accounts?.find(a => a.id === id)?.name ?? ''
}

/** An account's color, or a neutral one. */
export function accountColor(id: string | undefined): string {
  return ui.accounts?.accounts?.find(a => a.id === id)?.color || 'var(--muted)'
}

export function applyTheme(t: string) {
  const root = document.documentElement
  if (t === 'light' || t === 'dark') root.dataset.theme = t
  else delete root.dataset.theme
}

// Hidden in the tray, the UI asks the backend nothing (see refresher.ts).
const refresher = createRefresher(changed => {
  if (changed) ui.tick++
  refresh()
})

export function init() {
  refresh()
  EventsOn('changed', refresher.changed)
  let told = false // a window event is newer than WindowHidden's answer
  EventsOn('window', (shown: boolean) => { told = true; refresher.shown(shown) })
  EventsOn('toast', (t: string) => toast(t, 'ok'))
  EventsOn('toast:error', (t: string) => toast(t, 'err'))
  EventsOn('games:added', () => { ui.gamesAdded++ })
  EventsOn('busy', (b: app.Busy | null) => {
    const ended = ui.busy && !b
    ui.busy = b ?? null
    if (ended) refresh()
  })
  refresher.start()
  WindowHidden().then(h => { if (h && !told) refresher.shown(false) }, () => {})
}
