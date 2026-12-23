// Central run state manager — tracks active run, completed run history, and job queue.
// Event listeners are app-level (set up from App.tsx), same pattern as logStore/transferStore.

import { create } from 'zustand'
import * as App from '../../wailsjs/go/wailsapp/App'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import type { JobRow, PipelineLogEntry } from '../types/jobs'
import type {
  RunType,
  RunState,
  ActiveRun,
  CompletedRun,
  QueuedJob,
  PersistedActiveRun,
} from '../types/run'
import { useConfigStore } from './configStore'
import { makePendingJobRow } from '../utils/jobs'
import { computeStageStats } from '../utils/stageStats'
import { EVENT_NAMES, type StateChangeEventDTO, type LogEventDTO, type CompleteEventDTO } from '../types/events'

const ACTIVE_RUN_KEY = 'rescale-int-active-run'
const MAX_COMPLETED_RUNS = 20
const MAX_PIPELINE_LOGS = 200

// Known pipeline stages for log filtering
const PIPELINE_STAGES = new Set(['tar', 'upload', 'create', 'submit', 'pipeline'])

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

// PUR statuses for a job whose creation the platform never confirmed:
// 'creating' is written before the create call, 'indeterminate' when the answer
// to it was lost. Either way nobody knows whether the job exists.
const UNCONFIRMED_CREATE_STATUSES = new Set(['indeterminate', 'creating'])

// Create-stage outcomes that answer the question either way.
const RESOLVED_CREATE_STATUSES = new Set(['completed', 'success', 'failed'])

/**
 * Whether a row's job creation was left unresolved. Both stage fields are read
 * because the create-stage event carries the status before any poll has copied
 * it into the row's submit status. Exported for unit testing.
 */
export function isUnconfirmedRow(row: JobRow): boolean {
  const submit = row.submitStatus
  if (isCompletedRow(row) || submit === 'failed') {
    return false
  }
  // A known job id, or a create call that was answered, resolves the row
  // whatever its submit status says: a poll taken while that call was still
  // outstanding goes on reading 'creating' after the answer has arrived.
  if (row.jobId || RESOLVED_CREATE_STATUSES.has(row.createStatus)) return false
  return UNCONFIRMED_CREATE_STATUSES.has(submit) || UNCONFIRMED_CREATE_STATUSES.has(row.createStatus)
}

interface TerminalCounts {
  completed: number
  failed: number
  unconfirmed: number
}

/** Whether a row's job is done: submitted, or skipped as done already. */
export function isCompletedRow(j: JobRow): boolean {
  return j.submitStatus === 'completed' || j.submitStatus === 'success' || j.submitStatus === 'skipped'
}

/**
 * Whether a row has failed, in every view. A create call answered with a
 * rejection is a failure even while the row's submit status is a poll's stale
 * 'creating' — the same answer that stops isUnconfirmedRow counting the row as
 * unresolved.
 */
export function isFailedRow(j: JobRow): boolean {
  return j.submitStatus === 'failed' || j.tarStatus === 'failed' || j.uploadStatus === 'failed' ||
    j.createStatus === 'failed'
}

function countRows(rows: JobRow[]): TerminalCounts {
  return {
    completed: rows.filter(isCompletedRow).length,
    failed: rows.filter(isFailedRow).length,
    unconfirmed: rows.filter(isUnconfirmedRow).length,
  }
}

/**
 * A finished run's terminal counts. The backend is authoritative for every
 * field it reports, an explicit zero included — the rows are a snapshot, and
 * one taken while a create call was outstanding still reads 'creating' after
 * the answer arrived. Rows stand in for a field an older backend omits, and
 * for a report that covers no run at all (totalJobs 0: no engine, or a run
 * already reset).
 */
function terminalCounts(
  report: {
    totalJobs?: number
    successJobs?: number
    failedJobs?: number
    unconfirmedJobs?: number
  } | null | undefined,
  rows: JobRow[],
): TerminalCounts {
  const fromRows = countRows(rows)
  if (!report || !report.totalJobs) return fromRows
  return {
    completed: typeof report.successJobs === 'number' ? report.successJobs : fromRows.completed,
    failed: typeof report.failedJobs === 'number' ? report.failedJobs : fromRows.failed,
    unconfirmed: typeof report.unconfirmedJobs === 'number' ? report.unconfirmedJobs : fromRows.unconfirmed,
  }
}

// GetJobRows numbers a run's jobs from 1, and the jobs table a run's rows from 0.
function rowIndex(row: { index: number }): number {
  return row.index - 1
}

/**
 * Merge a polled JobRow snapshot into the store's existing row. Exported
 * for unit testing.
 *
 * Upload status downgrade guard: the backend state manager keeps
 * UploadStatus="pending" during an in-progress upload (both Single Job
 * localFiles and PUR only persist UploadStatus on terminal
 * success/failure). StateChangeEvent handling flips the store to
 * "in_progress" as progress comes in. This merge must not let a
 * subsequent poll overwrite that event-derived "in_progress" with the
 * backend's still-"pending" value while uploadProgress > 0 — doing so
 * would hide the percentage badge rendered by JobsTable.
 */
export function mergePolledJobRow(existing: JobRow | undefined, polled: JobRow): JobRow {
  // The backend sends a fraction, a row holds a percentage.
  const uploadProgress = polled.uploadProgress * 100
  if (!existing) return { ...polled, uploadProgress }
  const uploadDowngradeBlocked =
    existing.uploadStatus === 'in_progress' &&
    existing.uploadProgress > 0 &&
    polled.uploadStatus === 'pending'
  return {
    ...existing,
    tarStatus: polled.tarStatus || existing.tarStatus,
    uploadStatus: uploadDowngradeBlocked
      ? existing.uploadStatus
      : (polled.uploadStatus || existing.uploadStatus),
    submitStatus: polled.submitStatus || existing.submitStatus,
    jobId: polled.jobId || existing.jobId,
    error: polled.error || existing.error,
    // The backend sends none. A job that has an ID was created, though two jobs
    // of one name get no event that says so.
    createStatus: polled.jobId && !RESOLVED_CREATE_STATUSES.has(existing.createStatus) ? 'completed'
      : existing.createStatus || polled.createStatus,
    uploadProgress: uploadProgress > 0 ? uploadProgress : existing.uploadProgress,
    status: existing.status === 'failed' ? 'failed'
      : (polled.submitStatus === 'success' ? 'completed' : existing.status),
  }
}

// Merges the rows of a poll into a run's own. By number, since two jobs can have
// one name: a scan of Run_1_a and Run_1_b names both after the 1.
function mergePolledRows(existing: JobRow[], polled: JobRow[]): JobRow[] {
  return polled.map((r) => {
    const index = rowIndex(r)
    return mergePolledJobRow(existing.find((e) => e.index === index), { ...r, index })
  })
}

/**
 * Whether a cancelled run is still stopping: a run is listed among the
 * completed ones once it has ended.
 */
export function isStopping({ activeRun, completedRuns }: Pick<RunStore, 'activeRun' | 'completedRuns'>): boolean {
  return activeRun?.status === 'cancelled' && !completedRuns.some((r) => r.runId === activeRun.runId)
}

/** Why a start was refused, for the step it was made from. */
export function startRefusal(what: 'run' | 'job', err: unknown): string {
  const reason = err instanceof Error ? err.message : String(err)
  const hint = reason.includes('already in progress') && isStopping(useRunStore.getState())
    ? '. The run you cancelled is still stopping: start again once it has stopped, or restart Interlink if it never does.'
    : ''
  return `The ${what} was not started: ${reason}${hint}`
}

// The account and platform a run started now would go to: the backend's, once it
// has answered the last save.
function accountInUse(): Promise<string> {
  const account = useConfigStore.getState().waitForSave().then(() => App.GetConfig())
    .then(({ apiBaseUrl, apiKey }) => `${apiBaseUrl} ${apiKey}`)
  // A failure is for the start of the queued run to show, which can be long after.
  account.catch(() => {})
  return account
}

interface RunStore {
  activeRun: ActiveRun | null
  completedRuns: CompletedRun[]
  queuedJob: QueuedJob | null // Kept after a refusal ('failed:...') until started again or dropped
  queueStatus: string | null  // 'queued' | 'starting' | 'started' | 'failed:...' | null
  purViewMode: 'auto' | 'monitor' | 'configure'

  // Actions
  registerRun: (runId: string, runType: RunType, totalJobs: number, initialJobRows: JobRow[]) => void
  clearActiveRun: () => Promise<void>
  setQueuedJob: (job: QueuedJob | null) => void
  setQueueStatus: (status: string | null) => void
  startQueuedAgain: () => void // After a refusal: at once, or when the active or stopping run ends
  dropQueued: () => void
  setPurViewMode: (mode: 'auto' | 'monitor' | 'configure') => void
  cancelRun: () => Promise<void>

  // App-level event listeners (called from App.tsx, always active)
  setupEventListeners: () => () => void

  // Restart recovery
  recoverFromRestart: () => Promise<void>

  // Polling for reconciliation
  startPolling: (intervalMs?: number) => void
  stopPolling: () => void

  // Internal
  _pollInterval: ReturnType<typeof setInterval> | null
  _eventListenersSetup: boolean
  _queuedFor: Promise<string> | null // The accountInUse when the queued run was last asked for
}

export const useRunStore = create<RunStore>((set, get) => ({
  activeRun: null,
  completedRuns: [],
  queuedJob: null,
  queueStatus: null,
  purViewMode: 'auto',

  _pollInterval: null,
  _eventListenersSetup: false,
  _queuedFor: null,

  registerRun: (runId, runType, totalJobs, initialJobRows) => {
    const activeRun: ActiveRun = {
      runId,
      runType,
      startTime: Date.now(),
      status: 'active',
      totalJobs,
      completedJobs: 0,
      failedJobs: 0,
      unconfirmedJobs: 0,
      durationMs: 0,
      jobRows: initialJobRows,
      pipelineStageStats: computeStageStats(initialJobRows),
      pipelineLogs: [],
    }
    set({ activeRun, purViewMode: 'auto' })

    // Persist to localStorage for restart recovery
    try {
      const persisted: PersistedActiveRun = {
        runId,
        runType,
        startTime: activeRun.startTime,
        totalJobs,
      }
      localStorage.setItem(ACTIVE_RUN_KEY, JSON.stringify(persisted))
    } catch { /* ignore localStorage errors */ }
  },

  clearActiveRun: async () => {
    // A run that is still stopping stays the active one until it has ended. Reset
    // now, the backend would start another beside it and take the end of this one
    // for the end of that.
    if (isStopping(get())) return
    get().stopPolling()
    set((prev) => ({ activeRun: null, purViewMode: 'auto', queueStatus: prev.queuedJob ? prev.queueStatus : null }))
    try {
      localStorage.removeItem(ACTIVE_RUN_KEY)
    } catch { /* ignore */ }

    // Call backend ResetRun to free engine state, unless it runs the queued run
    // by now, which a reset would cancel.
    try {
      if ((await App.GetRunStatus()).state !== 'running') await App.ResetRun()
    } catch { /* ignore — may already be idle */ }
  },

  setQueuedJob: (job) => set({ queuedJob: job, _queuedFor: accountInUse() }),
  setQueueStatus: (status) => set({ queueStatus: status }),
  startQueuedAgain: () => {
    set({ _queuedFor: accountInUse() })
    if (get().activeRun?.status === 'active' || isStopping(get())) set({ queueStatus: 'queued' })
    else void startQueuedJobWithRetry()
  },
  dropQueued: () => set({ queuedJob: null, queueStatus: null }),

  setPurViewMode: (mode) => set({ purViewMode: mode }),

  cancelRun: async () => {
    const { activeRun } = get()
    if (!activeRun || activeRun.status !== 'active') return

    // Set cancelled at once, before the backend confirms it
    set((prev) => ({
      activeRun: prev.activeRun ? { ...prev.activeRun, status: 'cancelled' as RunState } : null,
    }))

    try {
      await App.CancelRun()
    } catch (err) {
      // Handle "no run in progress" gracefully (race with completion)
      const errMsg = err instanceof Error ? err.message : String(err)
      if (!errMsg.includes('no run') && !errMsg.includes('not in progress')) {
        console.error('Failed to cancel run:', err)
      }
    }

    // Its completion event ends the run, with what became of each job, however
    // long the pipeline takes to stop. A run that is over without one ends here.
    let status
    do {
      await sleep(5000)
      status = await App.GetRunStatus()
      if (get().activeRun?.runId !== activeRun.runId) return
    } while (status.state === 'running')
    finishRun(status)
    startQueued()
  },

  setupEventListeners: () => {
    if (get()._eventListenersSetup) {
      return () => {} // Already set up
    }

    // Unsubscribe callbacks, never EventsOff, which would remove logStore's listeners too
    const unsubStateChange = EventsOn(EVENT_NAMES.STATE_CHANGE, (data: StateChangeEventDTO) => {
      const { activeRun } = get()
      if (!activeRun || activeRun.status !== 'active') return

      set((prev) => {
        if (!prev.activeRun) return prev
        const jobRows = [...prev.activeRun.jobRows]
        const named = jobRows.filter((r) => r.jobName === data.jobName)
        if (named.length !== 1) return prev // of two jobs with one name, the next poll says which
        const idx = jobRows.indexOf(named[0])

        const row = { ...jobRows[idx] }
        if (data.stage === 'tar') row.tarStatus = data.newStatus
        else if (data.stage === 'upload') {
          row.uploadStatus = data.newStatus
          if (data.uploadProgress > 0) row.uploadProgress = data.uploadProgress * 100
        }
        else if (data.stage === 'create') row.createStatus = data.newStatus
        else if (data.stage === 'submit') row.submitStatus = data.newStatus

        if (data.jobId) row.jobId = data.jobId
        if (data.errorMessage) row.error = data.errorMessage
        if (data.newStatus === 'failed') row.status = 'failed'
        else if (data.newStatus === 'completed' && data.stage === 'submit') row.status = 'completed'

        jobRows[idx] = row

        const stageStats = computeStageStats(jobRows)
        const counts = countRows(jobRows)

        return {
          activeRun: {
            ...prev.activeRun,
            jobRows,
            pipelineStageStats: stageStats,
            completedJobs: counts.completed,
            failedJobs: counts.failed,
            unconfirmedJobs: counts.unconfirmed,
            durationMs: Date.now() - prev.activeRun.startTime,
          },
        }
      })
    })

    // LogEventDTO's fields are jobName and stage, not detail or category
    const unsubLog = EventsOn(EVENT_NAMES.LOG, (data: LogEventDTO) => {
      const { activeRun } = get()
      if (!activeRun || activeRun.status !== 'active') return

      // Log filtering: only capture pipeline-relevant entries
      if (!data.jobName && !PIPELINE_STAGES.has(data.stage)) return

      set((prev) => {
        if (!prev.activeRun) return prev
        const entry: PipelineLogEntry = {
          timestamp: Date.now(),
          level: data.level,
          message: data.message,
          jobName: data.jobName || undefined,
        }
        const logs = [...prev.activeRun.pipelineLogs, entry].slice(-MAX_PIPELINE_LOGS)
        return {
          activeRun: { ...prev.activeRun, pipelineLogs: logs },
        }
      })
    })

    const unsubComplete = EventsOn(EVENT_NAMES.COMPLETE, (data: CompleteEventDTO) => {
      finishRun(data)
      startQueued()
    })

    set({ _eventListenersSetup: true })

    return () => {
      // Only this store's listeners, through their unsubscribe callbacks
      unsubStateChange()
      unsubLog()
      unsubComplete()
      set({ _eventListenersSetup: false })
    }
  },

  recoverFromRestart: async () => {
    // Read the persisted active run from localStorage
    let persisted: PersistedActiveRun | null = null
    try {
      const raw = localStorage.getItem(ACTIVE_RUN_KEY)
      if (raw) persisted = JSON.parse(raw)
    } catch { /* ignore */ }

    if (!persisted) return

    try {
      // Check if the engine is still running (edge case: app reconnected, not truly restarted)
      const status = await App.GetRunStatus()
      if (status.state === 'running') {
        // Re-establish monitoring — build activeRun from current state
        const rows = await App.GetJobRows()
        const jobRows: JobRow[] = (rows || []).map((r) => ({
          index: rowIndex(r),
          directory: r.directory || '',
          jobName: r.jobName || '',
          tarStatus: r.tarStatus || 'pending',
          uploadStatus: r.uploadStatus || 'pending',
          uploadProgress: (r.uploadProgress || 0) * 100,
          createStatus: r.createStatus || '',
          submitStatus: r.submitStatus || 'pending',
          status: r.submitStatus || 'pending',
          jobId: r.jobId || '',
          error: r.error || '',
        }))

        const activeRun: ActiveRun = {
          runId: persisted.runId,
          runType: persisted.runType,
          startTime: persisted.startTime,
          status: 'active',
          totalJobs: persisted.totalJobs,
          completedJobs: 0,
          failedJobs: 0,
          unconfirmedJobs: jobRows.filter(isUnconfirmedRow).length,
          durationMs: Date.now() - persisted.startTime,
          jobRows,
          pipelineStageStats: computeStageStats(jobRows),
          pipelineLogs: [],
        }
        set({ activeRun })
        get().startPolling(3000)
        return
      }

      // Engine is idle — try loading historical state from disk
      try {
        const historicalRows = await App.GetHistoricalJobRows(persisted.runId)
        if (historicalRows && historicalRows.length > 0) {
          const jobRows: JobRow[] = historicalRows.map((r, i) => ({
            index: r.index ?? i,
            directory: r.directory || '',
            jobName: r.jobName || '',
            tarStatus: r.tarStatus || '',
            uploadStatus: r.uploadStatus || '',
            uploadProgress: 0,
            createStatus: r.createStatus || '',
            submitStatus: r.submitStatus || '',
            status: r.submitStatus || '',
            jobId: r.jobId || '',
            error: r.error || '',
          }))

          // Classify final status from rows
          const { completed, failed, unconfirmed } = countRows(jobRows)
          const pending = jobRows.length - completed - failed - unconfirmed

          let finalStatus: CompletedRun['finalStatus']
          if (pending > 0) {
            finalStatus = 'interrupted' // Run was cut short by app close/crash
          } else if (failed > 0) {
            finalStatus = 'failed'
          } else if (unconfirmed > 0) {
            finalStatus = 'unconfirmed'
          } else {
            finalStatus = 'completed'
          }

          const completedRun: CompletedRun = {
            runId: persisted.runId,
            runType: persisted.runType,
            startTime: persisted.startTime,
            totalJobs: persisted.totalJobs,
            completedJobs: completed,
            failedJobs: failed,
            unconfirmedJobs: unconfirmed,
            durationMs: Date.now() - persisted.startTime,
            jobRows,
            finalStatus,
          }

          set((prev) => ({
            completedRuns: [completedRun, ...prev.completedRuns].slice(0, MAX_COMPLETED_RUNS),
          }))
        }
      } catch {
        // State file doesn't exist or can't be loaded — clean up silently
      }
    } catch {
      // Engine not available — clean up
    }

    try { localStorage.removeItem(ACTIVE_RUN_KEY) } catch { /* ignore */ }
  },

  startPolling: (intervalMs = 3000) => {
    const { _pollInterval } = get()
    if (_pollInterval) return // Already polling

    const refreshRunStatus = async () => {
      const { activeRun } = get()
      if (!activeRun || activeRun.status !== 'active') {
        get().stopPolling()
        return
      }
      const { runId } = activeRun

      try {
        const [status, rows] = await Promise.all([
          App.GetRunStatus(),
          App.GetJobRows(),
        ])

        // The run this poll was issued for may have finished, been cancelled or
        // been replaced by another while the call was outstanding. Its snapshot
        // is older than whatever ended the run, so it is dropped rather than
        // applied over the finalized rows and counts.
        const settled = get().activeRun
        if (!settled || settled.status !== 'active' || settled.runId !== runId) return

        set((prev) => {
          if (!prev.activeRun) return prev

          // Guard: empty poll during active run preserves existing rows
          if (!rows?.length && prev.activeRun.jobRows.length > 0) {
            return prev
          }

          const mergedRows = mergePolledRows(prev.activeRun.jobRows, rows || [])
          const stageStats = computeStageStats(mergedRows)
          const counts = countRows(mergedRows)

          return {
            activeRun: {
              ...prev.activeRun,
              jobRows: mergedRows,
              pipelineStageStats: stageStats,
              completedJobs: counts.completed,
              failedJobs: counts.failed,
              unconfirmedJobs: counts.unconfirmed,
              durationMs: Date.now() - prev.activeRun.startTime,
            },
          }
        })

        // The run is over, and its completion event may never come
        if (status.state === 'completed' || status.state === 'failed' ||
            status.state === 'unconfirmed' || status.state === 'idle') {
          finishRun(status)
          startQueued()
        }
      } catch (err) {
        console.error('runStore: poll failed:', err)
      }
    }

    // Initial fetch
    refreshRunStatus()

    const interval = setInterval(refreshRunStatus, intervalMs)
    set({ _pollInterval: interval })
  },

  stopPolling: () => {
    const { _pollInterval } = get()
    if (_pollInterval) {
      clearInterval(_pollInterval)
      set({ _pollInterval: null })
    }
  },
}))

// Ends the active run with the counts of the backend's report.
function finishRun(report: Parameters<typeof terminalCounts>[0]) {
  const { activeRun, completedRuns, stopPolling } = useRunStore.getState()
  // Once per run: its completion event can come after a poll has ended it.
  if (!activeRun || completedRuns.some((r) => r.runId === activeRun.runId)) return
  stopPolling()

  const { runId, runType, startTime, totalJobs, jobRows } = activeRun
  const { completed, failed, unconfirmed } = terminalCounts(report, jobRows)
  let finalStatus: CompletedRun['finalStatus'] = 'completed'
  if (activeRun.status === 'cancelled') {
    finalStatus = 'cancelled'
  } else if (failed > 0) {
    finalStatus = 'failed'
  } else if (unconfirmed > 0) {
    // Nothing failed, but the platform may hold jobs this run cannot account
    // for: not a completion.
    finalStatus = 'unconfirmed'
  } else if (completed < totalJobs) {
    // Over with jobs nobody has heard the end of
    finalStatus = 'interrupted'
  }

  const outcome = {
    completedJobs: completed,
    failedJobs: failed,
    unconfirmedJobs: unconfirmed,
    durationMs: Date.now() - startTime,
  }
  useRunStore.setState({
    activeRun: { ...activeRun, ...outcome, status: finalStatus },
    completedRuns: [{ runId, runType, startTime, totalJobs, jobRows, ...outcome, finalStatus }, ...completedRuns]
      .slice(0, MAX_COMPLETED_RUNS),
  })
  try { localStorage.removeItem(ACTIVE_RUN_KEY) } catch { /* ignore */ }
  void readFinalRows()
}

// Reads the rows of the run that has just ended: jobs that failed before the
// pipeline began have their reason there alone, and polling has stopped.
async function readFinalRows() {
  const run = useRunStore.getState().activeRun
  const rows = await App.GetJobRows()
  if (!run || !rows?.length) return
  const jobRows = mergePolledRows(run.jobRows, rows)
  useRunStore.setState((prev) => ({
    activeRun: prev.activeRun?.runId === run.runId
      ? { ...prev.activeRun, jobRows, pipelineStageStats: computeStageStats(jobRows) }
      : prev.activeRun,
    completedRuns: prev.completedRuns.map((r) => (r.runId === run.runId ? { ...r, jobRows } : r)),
  }))
}

// Starts the queued run once the one before it is over. A refused one waits for
// the user.
function startQueued() {
  const { queuedJob, queueStatus } = useRunStore.getState()
  if (queuedJob && queueStatus !== 'starting' && !queueStatus?.startsWith('failed')) void startQueuedJobWithRetry()
}

// Auto-start of the queued job, retrying with backoff
async function startQueuedJobWithRetry(maxAttempts = 5) {
  const store = useRunStore.getState()
  const queuedJob = store.queuedJob
  if (!queuedJob) return

  useRunStore.setState({ queueStatus: 'starting' })

  for (let attempt = 0; attempt < maxAttempts; attempt++) {
    await sleep(500 * (attempt + 1)) // 500ms, 1s, 1.5s, 2s, 2.5s
    if (useRunStore.getState().queuedJob !== queuedJob) return // started from its tab meanwhile

    try {
      const status = await App.GetRunStatus()
      if (status.state === 'running') continue // EndRun hasn't cleared yet

      const saveError = await useConfigStore.getState().waitForSave()
      if (saveError) throw new Error(saveError)

      const queuedFor = await useRunStore.getState()._queuedFor
      if (queuedFor && queuedFor !== await accountInUse()) {
        throw new Error('the API key or platform was changed after the run was queued. Start Again starts it with the new one.')
      }

      // Safe to start
      if (queuedJob.runType === 'single') {
        const runId = await App.StartSingleJob(queuedJob.input)
        if (runId) {
          const jobRows: JobRow[] = [makePendingJobRow({
            index: 0,
            directory: '',
            jobName: queuedJob.input.job?.jobName || 'Job',
          })]
          useRunStore.getState().registerRun(runId, 'single', 1, jobRows)
          useRunStore.getState().startPolling(1000)
        }
      } else {
        const runId = await App.StartBulkRunWithOptions(
          queuedJob.input.jobs,
          queuedJob.input.opts,
        )
        if (runId) {
          const jobRows: JobRow[] = queuedJob.input.jobs.map((job, i) => makePendingJobRow({
            index: i,
            directory: job.directory || '',
            jobName: job.jobName || `Job_${i + 1}`,
          }))
          useRunStore.getState().registerRun(runId, 'pur', queuedJob.input.jobs.length, jobRows)
          useRunStore.getState().startPolling(3000)
        }
      }

      useRunStore.setState({ queuedJob: null, queueStatus: 'started' })
      // Clear 'started' status after a few seconds
      setTimeout(() => {
        useRunStore.setState((prev) =>
          prev.queueStatus === 'started' ? { queueStatus: null } : prev
        )
      }, 3000)
      return
    } catch (err) {
      const errMsg = String(err)
      if (errMsg.includes('already in progress')) continue
      queueRefused(queuedJob, err instanceof Error ? err.message : errMsg)
      return
    }
  }

  queueRefused(queuedJob, 'run still active after retries')
}

// Keeps a queued run that could not start, for the user to start again, and
// brings the PUR tab back from the finished run to its steps, where that is shown.
function queueRefused(queuedJob: QueuedJob, reason: string) {
  useRunStore.setState((prev) => ({
    queueStatus: `failed: ${reason}`,
    purViewMode: queuedJob.runType === 'pur' ? 'configure' : prev.purViewMode,
  }))
}
