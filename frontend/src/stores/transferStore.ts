import { create } from 'zustand'
import * as App from '../../wailsjs/go/wailsapp/App'
import { wailsapp } from '../../wailsjs/go/models'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import { TransferEventDTO, EnumerationEventDTO, BatchProgressEventDTO, EVENT_NAMES } from '../types/events'

type TransferErrorType = 'disk_space' | 'generic'

export function classifyError(error: string | undefined): TransferErrorType {
  if (!error) return 'generic'
  const lower = error.toLowerCase()
  if (
    lower.includes('insufficient disk space') ||
    lower.includes('no space left on device') ||
    lower.includes('disk full') ||
    lower.includes('out of disk space') ||
    lower.includes('not enough space') ||
    lower.includes('disk quota exceeded') ||
    // Darwin's strerror(EDQUOT) spells it "Disc quota exceeded"; Linux uses "Disk".
    lower.includes('disc quota exceeded') ||
    lower.includes('enospc')
  ) return 'disk_space'
  return 'generic'
}

export function extractDiskSpaceInfo(error: string): { available: string; needed: string } | null {
  const availMatch = error.match(/have ([\d.]+\s*[KMGT]?B) available/i)
  const needMatch = error.match(/need ([\d.]+\s*[KMGT]?B)/i)
  if (!availMatch) return null
  return { available: availMatch[1], needed: needMatch ? needMatch[1] : 'unknown' }
}

// Orders transfers latest-ended first. Compares times, not their text: the
// GUI's own transfers carry this machine's UTC offset, the daemon's carry UTC.
export function byLatestEnd(a: TransferTask, b: TransferTask): number {
  const endedAt = (t: TransferTask) => new Date(t.completedAt || 0).getTime() || 0
  return endedAt(b) - endedAt(a)
}

export interface Enumeration {
  id: string
  folderName: string
  direction: 'upload' | 'download'
  foldersFound: number
  filesFound: number
  bytesFound: number
  isComplete: boolean
  error?: string
  statusMessage?: string
  completedAt?: number      // Timestamp when isComplete was set
  lastEventAt: number       // Timestamp of last event received (for staleness-based fallback)
  phase?: string            // "scanning", "creating_folders", "complete", "error"
  foldersTotal?: number     // Total folders to create
  foldersCreated?: number   // Folders created so far
}

export type TransferBatch = wailsapp.TransferBatchDTO

// Extended transfer task with UI state
export interface TransferTask extends wailsapp.TransferTaskDTO {
  // UI state
  speedFormatted: string // Formatted speed string
  etaFormatted: string // Formatted ETA string
  errorType?: TransferErrorType
}

// Transfer statistics
interface TransferStats extends wailsapp.TransferStatsDTO {
  totalActive: number
}

// Daemon transfers are merged into the tasks and batches arrays with
// sourceLabel='Daemon'; there is no separate list of them.

interface TransferStore {
  // State
  tasks: TransferTask[]
  stats: TransferStats
  enumerations: Enumeration[]
  batches: TransferBatch[]
  expandedBatches: Set<string>
  batchTasks: Map<string, TransferTask[]>
  batchEpochs: Map<string, number> // Epoch counter per batch for stale-response protection
  batchStatusFilter: Map<string, string> // Per-batch status filter ("" = all, "active", "completed", "failed", "cancelled")
  folderCheckStatus: { folderName: string; message: string } | null
  actionError: string | null // What the last Cancel or Retry could not do, until dismissed or the next one
  isPolling: boolean

  // Actions
  fetchStats: () => Promise<void>
  // refreshExpanded also re-fetches the first page of every expanded batch.
  // Defaults to true; the poll loop passes false on most ticks (see startPolling).
  fetchBatches: (refreshExpanded?: boolean) => Promise<void>
  fetchDaemonSnapshot: () => Promise<void>
  fetchUngroupedTasks: () => Promise<void>
  fetchBatchTasks: (batchID: string, offset: number, limit: number) => Promise<void>
  startPolling: (intervalMs?: number) => void
  stopPolling: () => void
  cancelTransfer: (taskId: string) => Promise<void>
  cancelAllTransfers: () => Promise<void>
  cancelBatch: (batchID: string) => Promise<void>
  retryTransfer: (taskId: string) => Promise<string | null>
  retryFailedInBatch: (batchID: string) => Promise<void>
  clearCompletedTransfers: () => Promise<void>
  toggleBatchExpanded: (batchID: string) => void
  setBatchStatusFilter: (batchID: string, filter: string) => void
  handleTransferEvent: (event: TransferEventDTO) => void
  handleEnumerationEvent: (event: EnumerationEventDTO) => void
  handleBatchProgressEvent: (event: BatchProgressEventDTO) => void
  setFolderCheckStatus: (status: { folderName: string; message: string } | null) => void
  dismissActionError: () => void

  // App-level event listeners (always active, unlike polling which is tab-specific)
  setupEventListeners: () => () => void

  // Internal
  _pollStop: (() => void) | null
  _appEventListenersSetup: boolean
}

// Format speed in bytes/sec to human readable
// Defensive: handle undefined/NaN values (issue #18)
export function formatSpeed(bytesPerSec: number): string {
  // Handle undefined, NaN, or non-finite values
  if (typeof bytesPerSec !== 'number' || !Number.isFinite(bytesPerSec) || bytesPerSec <= 0) return ''
  const units = ['B/s', 'KB/s', 'MB/s', 'GB/s']
  const exp = Math.min(Math.floor(Math.log(bytesPerSec) / Math.log(1024)), units.length - 1)
  const speed = bytesPerSec / Math.pow(1024, exp)
  return `${speed.toFixed(1)} ${units[exp]}`
}

// Format ETA in milliseconds to human readable
// Defensive: handle undefined/NaN values (issue #18)
export function formatETA(etaMs: number): string {
  // Handle undefined, NaN, or non-finite values
  if (typeof etaMs !== 'number' || !Number.isFinite(etaMs) || etaMs <= 0) return ''
  const seconds = Math.floor(etaMs / 1000)
  if (seconds < 60) return `${seconds}s`
  const minutes = Math.floor(seconds / 60)
  const remainingSeconds = seconds % 60
  if (minutes < 60) return `${minutes}m ${remainingSeconds}s`
  const hours = Math.floor(minutes / 60)
  const remainingMinutes = minutes % 60
  return `${hours}h ${remainingMinutes}m`
}

// The daemon sends times as Unix milliseconds, and none for a step not reached.
// A transfer carries them as text, as the GUI's own transfers do.
function isoTime(unixMs?: number): string {
  return unixMs ? new Date(unixMs).toISOString() : ''
}

// Convert DTO to enhanced TransferTask
function enhanceTask(dto: wailsapp.TransferTaskDTO): TransferTask {
  return {
    ...dto,
    speedFormatted: formatSpeed(dto.speed),
    etaFormatted: dto.speed > 0 && dto.size > 0
      ? formatETA(((dto.size * (1 - dto.progress)) / dto.speed) * 1000)
      : '',
    errorType: classifyError(dto.error),
  }
}

// Rows inside an expanded batch are refreshed once every this many poll ticks.
// Their aggregate counters come from batch progress events, so a full page
// re-fetch per tick bought little and cost one IPC round trip per expanded
// batch per tick.
const EXPANDED_BATCH_REFRESH_TICKS = 4

// Page size for a batch's task rows: what expanding it and "Show more" ask for.
export const BATCH_PAGE_SIZE = 50

// How many rows a refresh of an expanded batch asks for: all those on screen, so
// that the ones "Show more" added are kept and are as current as the first page.
function refreshLimit(batchTasks: Map<string, TransferTask[]>, batchID: string): number {
  return Math.max(batchTasks.get(batchID)?.length ?? 0, BATCH_PAGE_SIZE)
}

function isDaemonBatch(batches: TransferBatch[], batchID: string): boolean {
  return batches.find(b => b.batchID === batchID)?.sourceLabel === 'Daemon'
}

// Whether a file in this state is listed under a batch's status filter, as the
// backend decides it for the app's own batches.
function matchesStatusFilter(state: string, filter: string): boolean {
  if (filter === 'inprogress') return state === 'active' || state === 'initializing'
  return !filter || state === filter
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

// A listed task, with those of the opened batches.
function findTask({ tasks, batchTasks }: TransferStore, taskId: string): TransferTask | undefined {
  return [...tasks, ...[...batchTasks.values()].flat()].find(t => t.id === taskId)
}

// Actions route to the daemon when sourceLabel === 'Daemon', otherwise to the
// local engine. Daemon rows talk to the daemon over IPC via the CancelDaemon* /
// RetryFailedInDaemonBatch Wails bindings.
function cancelTaskCall(taskId: string, sourceLabel?: string): Promise<void> {
  return sourceLabel === 'Daemon' ? App.CancelDaemonTransfer(taskId) : App.CancelTransfer(taskId)
}

function cancelBatchCall(batchID: string, sourceLabel?: string): Promise<void> {
  return sourceLabel === 'Daemon' ? App.CancelDaemonBatch(batchID) : App.CancelBatch(batchID)
}

// Resolves to null, or to what could not be cancelled and why. A transfer that
// ended, or left the queue, before the cancel reached it needs none.
async function tryCancel(name: string, cancel: () => Promise<void>): Promise<string | null> {
  try {
    await cancel()
  } catch (error) {
    if (!/task (not found|is not cancellable)/.test(errorText(error))) {
      console.error('Failed to cancel transfer:', error)
      return `${name}: ${errorText(error)}`
    }
  }
  return null
}

function cancelFailure(results: (string | null)[]): string | null {
  const failures = results.filter(result => result !== null)
  if (failures.length === 0) return null
  const more = failures.length > 3 ? `; and ${failures.length - 3} more` : ''
  return `Could not cancel ${failures.slice(0, 3).join('; ')}${more}.`
}

// Stopped auto-download takes its rows with it, and started again it lists none
// of them, so there is no Retry to go back to: its next checks take the job up,
// unless its attempts are used up (MaxDownloadAttempts in internal/daemon).
function retryFailure(what: string, error: unknown, sourceLabel?: string): string {
  const hint = sourceLabel === 'Daemon'
    ? ' If auto-download is not running, start it in the Setup tab: it tries unfinished jobs again by itself.' +
      ' After 5 failed attempts it holds a job until you run: rescale-int daemon retry --all'
    : ''
  return `Could not retry ${what}: ${errorText(error)}.${hint}`
}

const initialStats: TransferStats = {
  queued: 0,
  initializing: 0,
  active: 0,
  paused: 0,
  completed: 0,
  failed: 0,
  cancelled: 0,
  total: 0,
  totalActive: 0,
}

export const useTransferStore = create<TransferStore>((set, get) => ({
  tasks: [],
  stats: initialStats,
  enumerations: [],
  batches: [],
  expandedBatches: new Set<string>(),
  batchTasks: new Map<string, TransferTask[]>(),
  batchEpochs: new Map<string, number>(), // Epoch counter per batch for stale-response protection
  batchStatusFilter: new Map<string, string>(),
  folderCheckStatus: null,
  actionError: null,
  isPolling: false,
  _pollStop: null,
  _appEventListenersSetup: false,

  // Fetch only ungrouped tasks (no batchID) -- lightweight for large batches
  //
  // Owns the non-Daemon rows only. Daemon rows are fetched separately by
  // fetchDaemonSnapshot and are carried through untouched, so the two fetches
  // running on the same tick can't wipe each other's rows.
  fetchUngroupedTasks: async () => {
    try {
      const tasks = await App.GetUngroupedTransferTasks()
      const local = (tasks || []).map(enhanceTask)
      set(state => ({
        // Same order fetchDaemonSnapshot writes (local rows first), so a tick
        // doesn't reshuffle the list.
        tasks: [...local, ...state.tasks.filter(t => t.sourceLabel === 'Daemon')],
      }))
    } catch {
      // Silent fail — the next poll tick asks again.
    }
  },

  fetchBatches: async (refreshExpanded = true) => {
    try {
      const batches = (await App.GetTransferBatches()) || []
      // Owns the non-Daemon batches only; Daemon batches come from
      // fetchDaemonSnapshot and are preserved (see fetchUngroupedTasks).
      set(state => ({
        batches: [...batches, ...state.batches.filter(b => b.sourceLabel === 'Daemon')],
      }))

      // Refresh expanded batch tasks. Awaited so the caller's tick covers the
      // whole cost of the poll instead of leaving N requests in flight.
      if (refreshExpanded) {
        const { expandedBatches, batchTasks } = get()
        await Promise.all(
          [...expandedBatches].map(batchID => get().fetchBatchTasks(batchID, 0, refreshLimit(batchTasks, batchID)))
        )
      }

      // Enumeration-to-batch reconciliation (4-layer removal)
      const batchIDs = new Set(batches.map(b => b.batchID))
      const now = Date.now()
      const enumerations = get().enumerations
      const toRemove: string[] = []

      for (const e of enumerations) {
        const hasMatchingBatch = batchIDs.has(e.id)

        if (e.isComplete && e.completedAt && hasMatchingBatch) {
          // Layer 1: isComplete + matching batch → remove after 500ms
          if (now - e.completedAt >= 500) {
            toRemove.push(e.id)
          }
        } else if (!e.isComplete && hasMatchingBatch) {
          // Layer 2: !isComplete but matching batch found → immediate removal
          // (handles dropped EventEnumerationCompleted)
          toRemove.push(e.id)
        } else if (!e.isComplete && !hasMatchingBatch && (now - e.lastEventAt > 30000)) {
          // Layer 3: !isComplete, no matching batch, stale for 30s → remove
          // Uses lastEventAt (staleness) not createdAt (absolute age) to avoid
          // prematurely removing long-running folder creation progress
          toRemove.push(e.id)
        } else if (e.isComplete && e.completedAt && !hasMatchingBatch && !e.error && (now - e.completedAt > 10000)) {
          // Completed but no batch appeared after 10s (empty folder, zero files).
          // Rows carrying an error are exempt: this reconciliation only runs
          // while the Transfers tab is active, so a scan that failed while the
          // user was on another tab would have its row removed by the first tick
          // after they arrive, before they could read it. Those rows stay until
          // "Clear Completed" acknowledges them.
          toRemove.push(e.id)
        }
      }

      if (toRemove.length > 0) {
        const removeSet = new Set(toRemove)
        set(s => ({
          enumerations: s.enumerations.filter(e => !removeSet.has(e.id))
        }))
      }
    } catch (error) {
      console.error('Failed to fetch batches:', error)
    }
  },

  // Fetch the daemon's snapshot (tasks + batches) and merge it into
  // the unified arrays. Daemon-labeled rows render with a Daemon badge in
  // the main Transfers tab; per-row cancel/retry routes to the daemon-side
  // Wails methods (see cancelBatch/cancelTransfer/retryFailedInBatch).
  fetchDaemonSnapshot: async () => {
    try {
      const snapshot = await App.GetDaemonTransferSnapshot()
      if (!snapshot) return

      const daemonTasks = (snapshot.tasks || []).map((t) => enhanceTask({
        id: t.id,
        type: t.type,
        state: t.state,
        name: t.name,
        source: t.source,
        dest: t.dest,
        size: t.size,
        progress: t.progress,
        speed: t.speed,
        error: t.error || '',
        sourceLabel: t.sourceLabel,
        batchID: t.batchId,
        batchLabel: t.batchLabel,
        createdAt: isoTime(t.createdAt),
        startedAt: isoTime(t.startedAt),
        completedAt: isoTime(t.completedAt),
      }))

      const daemonBatches = (snapshot.batches || []).map((b): TransferBatch => ({
        batchID: b.batchId,
        batchLabel: b.batchLabel,
        direction: b.direction,
        sourceLabel: b.sourceLabel,
        total: b.total,
        queued: b.queued,
        active: b.active,
        completed: b.completed,
        failed: b.failed,
        cancelled: b.cancelled,
        totalBytes: b.totalBytes,
        progress: b.progress,
        speed: b.speed,
        totalKnown: b.totalKnown,
        startedAtUnix: Math.floor((b.startedAt || 0) / 1000), // sent in milliseconds
        // The daemon sends none of the rest. What it has registered is what it
        // is known to have found: 0 here would make a finished one-file job
        // read "No files to download".
        discoveredTotal: b.total,
        discoveredBytes: b.totalBytes,
        filesPerSec: 0,
        etaSeconds: -1, // unknown
        skipped: 0,
        cancelRequested: false,
      }))

      set(state => {
        // Remove any existing Daemon-labeled entries, then append fresh.
        const keepBatches = state.batches.filter(b => b.sourceLabel !== 'Daemon')
        const keepTasks = state.tasks.filter(t => t.sourceLabel !== 'Daemon')
        return {
          batches: [...keepBatches, ...daemonBatches],
          tasks: [...keepTasks, ...daemonTasks],
        }
      })

      // The rows on screen under each expanded batch, from the same snapshot.
      const { expandedBatches, batchTasks } = get()
      for (const { batchID } of daemonBatches) {
        if (!expandedBatches.has(batchID)) continue
        void get().fetchBatchTasks(batchID, 0, refreshLimit(batchTasks, batchID))
      }
    } catch {
      // Silent fail — daemon may not be running.
    }
  },

  // Offset 0 replaces the rows of a batch, a later offset adds a page to them.
  fetchBatchTasks: async (batchID: string, offset: number, limit: number) => {
    try {
      const stateFilter = get().batchStatusFilter.get(batchID) || ''
      const fromDaemon = isDaemonBatch(get().batches, batchID)
      // Capture epoch before the async call
      const epochBefore = get().batchEpochs.get(batchID) ?? 0
      // The app's own queue does not know the daemon's files; its last snapshot
      // brought them all.
      const enhanced = fromDaemon
        ? get().tasks
          .filter(t => t.batchID === batchID && matchesStatusFilter(t.state, stateFilter))
          .slice(offset, offset + limit)
        : ((await App.GetBatchTasks(batchID, offset, limit, stateFilter)) || []).map(enhanceTask)

      // After await: check if batch was invalidated while request was in flight
      const epochAfter = get().batchEpochs.get(batchID) ?? 0
      // Stale response guard: discard if epoch changed during async call
      if (epochAfter !== epochBefore) return

      set(state => {
        const newMap = new Map(state.batchTasks)
        const existing = newMap.get(batchID) || []

        if (offset === 0) {
          // "Show more" added rows while this refresh was in flight, so it covers
          // only some of those on screen. The next one covers them all.
          if (limit < existing.length) return state
          newMap.set(batchID, enhanced)
        } else {
          // Append path ("Show more") — dedupe to handle rapid clicks.
          const existingIds = new Set(existing.map(t => t.id))
          const deduped = enhanced.filter(t => !existingIds.has(t.id))
          newMap.set(batchID, [...existing, ...deduped])
        }

        return { batchTasks: newMap }
      })
    } catch (error) {
      console.error('Failed to fetch batch tasks:', error)
    }
  },

  fetchStats: async () => {
    try {
      const stats = await App.GetTransferStats()
      set({
        stats: {
          ...stats,
          totalActive: stats.queued + stats.initializing + stats.active + stats.paused,
        },
      })
    } catch (error) {
      // Silent fail for stats
      console.error('Failed to fetch transfer stats:', error)
    }
  },

  // One tick at a time: the tick body is awaited in full and the next tick is
  // armed only once it settles. On a fixed interval, a call that outlasts the
  // interval makes the ticks overlap, and the pending IPC calls pile up faster
  // than they drain: a newly queued transfer can then take ~10s to appear while
  // a large batch is running.
  startPolling: (intervalMs = 500) => {
    if (get().isPolling) return

    let stopped = false
    let timer: ReturnType<typeof setTimeout> | null = null
    let ticks = 0

    const runTick = async () => {
      ticks++
      const refreshExpanded = ticks % EXPANDED_BATCH_REFRESH_TICKS === 0
      try {
        await Promise.all([
          get().fetchBatches(refreshExpanded),
          get().fetchUngroupedTasks(),
          get().fetchStats(),
          get().fetchDaemonSnapshot(),
        ])
      } finally {
        if (!stopped) {
          timer = setTimeout(runTick, intervalMs)
        }
      }
    }

    // Transfer and enumeration events are subscribed at app level
    // via setupEventListeners() so they persist when navigating away

    // Set the stop hook before the first tick so a stop that lands mid-tick is
    // seen by the re-arm check.
    set({
      isPolling: true,
      _pollStop: () => {
        stopped = true
        if (timer) clearTimeout(timer)
      },
    })

    void runTick()
  },

  stopPolling: () => {
    const { _pollStop } = get()

    if (_pollStop) {
      _pollStop()
    }

    set({
      isPolling: false,
      _pollStop: null,
      // Don't clear enumerations - they persist while scanning
    })
  },

  cancelTransfer: async (taskId: string) => {
    set({ actionError: null })
    const task = findTask(get(), taskId)
    const failure = await tryCancel(task?.name || 'the file', () => cancelTaskCall(taskId, task?.sourceLabel))
    set({ actionError: cancelFailure([failure]) })
    get().fetchUngroupedTasks()
    get().fetchDaemonSnapshot()
  },

  cancelAllTransfers: async () => {
    set({ actionError: null })
    const active = get().batches.filter(b => b.queued > 0 || b.active > 0 || !b.totalKnown)
    const inBatch = new Set(active.map(b => b.batchID))
    const items = [
      ...active.map(b => ({
        name: b.batchLabel, sourceLabel: b.sourceLabel, cancel: () => cancelBatchCall(b.batchID, b.sourceLabel),
      })),
      // The daemon's files are listed one by one too, and end with their batch.
      ...get().tasks
        .filter(t => ['queued', 'initializing', 'active', 'paused'].includes(t.state) && !inBatch.has(t.batchID ?? ''))
        .map(t => ({ name: t.name, sourceLabel: t.sourceLabel, cancel: () => cancelTaskCall(t.id, t.sourceLabel) })),
    ]
    // The app's own come first: a daemon that does not answer takes seconds each.
    const own = items.filter(item => item.sourceLabel !== 'Daemon')
    const daemon = items.filter(item => item.sourceLabel === 'Daemon')
    const failures: (string | null)[] = []
    for (const { name, cancel } of [...own, ...daemon]) {
      failures.push(await tryCancel(name, cancel))
    }
    set({ actionError: cancelFailure(failures) })
    get().fetchBatches()
    get().fetchUngroupedTasks()
    get().fetchDaemonSnapshot()
  },

  cancelBatch: async (batchID: string) => {
    set({ actionError: null })
    const batch = get().batches.find(b => b.batchID === batchID)
    const failure = await tryCancel(batch?.batchLabel || 'the batch', () => cancelBatchCall(batchID, batch?.sourceLabel))
    set(state => {
      const newMap = new Map(state.batchTasks)
      newMap.delete(batchID)
      const newEpochs = new Map(state.batchEpochs)
      newEpochs.set(batchID, (newEpochs.get(batchID) ?? 0) + 1)
      return { batchTasks: newMap, batchEpochs: newEpochs, actionError: cancelFailure([failure]) }
    })
    get().fetchBatches()
    get().fetchDaemonSnapshot()
  },

  retryTransfer: async (taskId: string) => {
    set({ actionError: null })
    const task = findTask(get(), taskId)
    try {
      if (task?.sourceLabel === 'Daemon') {
        // The daemon retries by batch only, so the job's other failed files are
        // retried with this one. The row's Retry button says so.
        await App.RetryFailedInDaemonBatch(task.batchID ?? '')
        get().fetchDaemonSnapshot()
        return taskId
      }
      const newTaskId = await App.RetryTransfer(taskId)
      get().fetchUngroupedTasks()
      return newTaskId
    } catch (error) {
      console.error('Failed to retry transfer:', error)
      set({ actionError: retryFailure(task?.name || 'the file', error, task?.sourceLabel) })
      return null
    }
  },

  retryFailedInBatch: async (batchID: string) => {
    set({ actionError: null })
    const batch = get().batches.find(b => b.batchID === batchID)
    try {
      if (batch?.sourceLabel === 'Daemon') {
        await App.RetryFailedInDaemonBatch(batchID)
      } else {
        await App.RetryFailedInBatch(batchID)
      }
      set(state => {
        const newMap = new Map(state.batchTasks)
        newMap.delete(batchID)
        const newEpochs = new Map(state.batchEpochs)
        newEpochs.set(batchID, (newEpochs.get(batchID) ?? 0) + 1)
        return { batchTasks: newMap, batchEpochs: newEpochs }
      })
      get().fetchBatches()
      get().fetchDaemonSnapshot()
    } catch (error) {
      console.error('Failed to retry failed in batch:', error)
      set({ actionError: retryFailure(`the failed files of ${batch?.batchLabel || 'the batch'}`, error, batch?.sourceLabel) })
    }
  },

  clearCompletedTransfers: async () => {
    try {
      await App.ClearCompletedTransfers()
    } catch (error) {
      console.error('Failed to clear completed transfers:', error)
      return
    }
    // Invalidate all expanded batch caches — composition changed
    set(state => {
      const newEpochs = new Map(state.batchEpochs)
      for (const batchID of state.expandedBatches) {
        newEpochs.set(batchID, (newEpochs.get(batchID) ?? 0) + 1)
      }
      return {
        batchTasks: new Map(),
        batchEpochs: newEpochs,
        // This is the acknowledgement that lets finished enumeration rows go,
        // including the errored ones that reconciliation deliberately keeps.
        enumerations: state.enumerations.filter(e => !e.isComplete),
      }
    })
    get().fetchBatches()
    get().fetchUngroupedTasks()
  },

  toggleBatchExpanded: (batchID: string) => {
    const expanded = new Set(get().expandedBatches)
    if (expanded.has(batchID)) {
      expanded.delete(batchID)
      // Clear cached tasks to free memory; bump epoch to discard any in-flight stale responses
      const newMap = new Map(get().batchTasks)
      newMap.delete(batchID)
      const newEpochs = new Map(get().batchEpochs)
      newEpochs.set(batchID, (newEpochs.get(batchID) ?? 0) + 1)
      const newFilters = new Map(get().batchStatusFilter)
      newFilters.delete(batchID)
      set({ expandedBatches: expanded, batchTasks: newMap, batchEpochs: newEpochs, batchStatusFilter: newFilters })
    } else {
      expanded.add(batchID)
      set({ expandedBatches: expanded })
      // Fetch first page of tasks
      get().fetchBatchTasks(batchID, 0, BATCH_PAGE_SIZE)
    }
  },

  setFolderCheckStatus: (status) => set({ folderCheckStatus: status }),
  dismissActionError: () => set({ actionError: null }),

  // Clears cached tasks, bumps epoch, and re-fetches page 0 with the new filter.
  setBatchStatusFilter: (batchID: string, filter: string) => {
    const newFilters = new Map(get().batchStatusFilter)
    if (filter) {
      newFilters.set(batchID, filter)
    } else {
      newFilters.delete(batchID)
    }
    // Clear cached tasks and bump epoch to invalidate in-flight responses
    const newMap = new Map(get().batchTasks)
    newMap.delete(batchID)
    const newEpochs = new Map(get().batchEpochs)
    newEpochs.set(batchID, (newEpochs.get(batchID) ?? 0) + 1)
    set({ batchStatusFilter: newFilters, batchTasks: newMap, batchEpochs: newEpochs })
    // Re-fetch with new filter
    get().fetchBatchTasks(batchID, 0, BATCH_PAGE_SIZE)
  },

  handleTransferEvent: (event: TransferEventDTO) => {
    // Update matching task with real-time progress (match by taskId)
    set(state => {
      const taskIndex = state.tasks.findIndex(t => t.id === event.taskId)
      if (taskIndex === -1) return state

      const updatedTasks = [...state.tasks]
      const task = { ...updatedTasks[taskIndex] }

      // Update progress from transfer event
      task.progress = event.progress
      task.speed = event.speed
      task.speedFormatted = formatSpeed(event.speed)
      // Calculate ETA: remaining bytes / speed
      if (event.speed > 0 && event.size > 0) {
        const remainingBytes = event.size * (1 - event.progress)
        task.etaFormatted = formatETA((remainingBytes / event.speed) * 1000)
      } else {
        task.etaFormatted = ''
      }

      // Update error if present
      if (event.error) {
        task.error = event.error
        task.errorType = classifyError(event.error)
      }

      updatedTasks[taskIndex] = task
      return { tasks: updatedTasks }
    })
  },

  handleBatchProgressEvent: (event: BatchProgressEventDTO) => {
    set(state => {
      const batchIndex = state.batches.findIndex(b => b.batchID === event.batchID)
      if (batchIndex === -1) {
        // Upsert -- create batch from PreRegisterBatch's immediate event
        // Clear pre-check row -- batch row is now visible as replacement
        const newBatch: TransferBatch = {
          batchID: event.batchID,
          batchLabel: event.label,
          direction: event.direction,
          sourceLabel: '',
          total: event.total,
          queued: event.queued,
          active: event.active,
          completed: event.completed,
          failed: event.failed,
          cancelled: event.cancelled,
          totalBytes: 0,
          progress: event.progress,
          speed: event.speed,
          totalKnown: event.totalKnown,
          filesPerSec: event.filesPerSec,
          etaSeconds: event.etaSeconds,
          discoveredTotal: event.discoveredTotal,
          discoveredBytes: event.discoveredBytes,
          startedAtUnix: 0, // Will be populated on next fetchBatches
          skipped: event.skipped,
          cancelRequested: event.cancelRequested,
        }
        return { batches: [...state.batches, newBatch], folderCheckStatus: null }
      }

      const updatedBatches = [...state.batches]
      updatedBatches[batchIndex] = {
        ...updatedBatches[batchIndex],
        total: event.total,         // Evolving total during streaming scan
        active: event.active,
        queued: event.queued,
        completed: event.completed,
        failed: event.failed,
        // Taken from the event, not left to the next poll: a batch cancelled
        // while the Transfers tab is in the background is not polled.
        cancelled: event.cancelled,
        cancelRequested: event.cancelRequested,
        progress: event.progress,
        speed: event.speed,
        totalKnown: event.totalKnown,
        filesPerSec: event.filesPerSec,
        etaSeconds: event.etaSeconds,
        discoveredTotal: event.discoveredTotal,
        discoveredBytes: event.discoveredBytes,
        skipped: event.skipped,
      }
      return { batches: updatedBatches }
    })
  },

  // Does not remove on completion -- removal is handled by fetchBatches reconciliation.
  // Ignores non-complete events for enumerations that already have a matching batch
  // (prevents phantom "Scanning" row flash during active downloads).
  handleEnumerationEvent: (event: EnumerationEventDTO) => {
    set(state => {
      // Defense-in-depth: if a batch already exists for this enumeration,
      // ignore non-complete progress events (batch row handles progress display)
      if (!event.isComplete) {
        const hasBatch = state.batches.some(b => b.batchID === event.id)
        if (hasBatch) return state
      }

      const existingIndex = state.enumerations.findIndex(e => e.id === event.id)
      const now = Date.now()

      if (event.isComplete) {
        // Mark as complete but do NOT start a removal timer — fetchBatches handles removal
        if (existingIndex !== -1) {
          const updated = [...state.enumerations]
          updated[existingIndex] = {
            ...updated[existingIndex],
            foldersFound: event.foldersFound,
            filesFound: event.filesFound,
            bytesFound: event.bytesFound,
            isComplete: true,
            completedAt: now,
            lastEventAt: now,
            error: event.error,
            statusMessage: event.statusMessage,
            phase: event.phase,
            foldersTotal: event.foldersTotal,
            foldersCreated: event.foldersCreated,
          }
          return { enumerations: updated, folderCheckStatus: null }
        }
        return { folderCheckStatus: null }
      }

      // Clear pre-check row when a visible replacement appears.
      // Upload enumerations in creating_folders phase are shown by TransfersTab filter,
      // so they provide visual continuity from the pre-check row.
      const clearPreCheck = event.phase === 'creating_folders'

      if (existingIndex === -1) {
        // New enumeration - add it
        return {
          ...(clearPreCheck ? { folderCheckStatus: null } : {}),
          enumerations: [...state.enumerations, {
            id: event.id,
            folderName: event.folderName,
            direction: event.direction,
            foldersFound: event.foldersFound,
            filesFound: event.filesFound,
            bytesFound: event.bytesFound,
            isComplete: event.isComplete,
            error: event.error,
            statusMessage: event.statusMessage,
            lastEventAt: now,
            phase: event.phase,
            foldersTotal: event.foldersTotal,
            foldersCreated: event.foldersCreated,
          }]
        }
      } else {
        // Update existing enumeration
        const updated = [...state.enumerations]
        updated[existingIndex] = {
          ...updated[existingIndex],
          foldersFound: event.foldersFound,
          filesFound: event.filesFound,
          bytesFound: event.bytesFound,
          statusMessage: event.statusMessage,
          lastEventAt: now,
          phase: event.phase,
          foldersTotal: event.foldersTotal,
          foldersCreated: event.foldersCreated,
        }
        return {
          ...(clearPreCheck ? { folderCheckStatus: null } : {}),
          enumerations: updated,
        }
      }
    })
  },

  // Set up event listeners at app level (always active).
  // This ensures enumeration and transfer events are captured even when not on Transfers tab.
  setupEventListeners: () => {
    const state = get()
    if (state._appEventListenersSetup) {
      // Already set up, return no-op cleanup
      return () => {}
    }

    // Subscribe to transfer events
    const unsubscribeTransfer = EventsOn(EVENT_NAMES.TRANSFER, (event: TransferEventDTO) => {
      get().handleTransferEvent(event)
    })

    // Subscribe to enumeration events
    const unsubscribeEnumeration = EventsOn(EVENT_NAMES.ENUMERATION, (event: EnumerationEventDTO) => {
      get().handleEnumerationEvent(event)
    })

    const unsubscribeBatchProgress = EventsOn(EVENT_NAMES.BATCH_PROGRESS, (event: BatchProgressEventDTO) => {
      get().handleBatchProgressEvent(event)
    })

    set({ _appEventListenersSetup: true })

    // Return cleanup function
    return () => {
      unsubscribeTransfer()
      unsubscribeEnumeration()
      unsubscribeBatchProgress()
      set({ _appEventListenersSetup: false })
    }
  },
}))
