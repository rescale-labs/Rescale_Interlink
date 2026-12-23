import { describe, it, expect, afterEach, vi } from 'vitest'
import { createElement } from 'react'
import { cleanup, render, screen } from '@testing-library/react'
import { JobsTable } from '../components/widgets'
import { isUnconfirmedRow, mergePolledJobRow, useRunStore } from './runStore'
import type { JobRow } from '../types/jobs'

// The shared setup mock hands out a fresh unsubscribe per EventsOn call and
// drops the handler; these tests have to call the handlers themselves.
const runtime = vi.hoisted(() => ({
  handlers: new Map<string, (data: unknown) => void>(),
  EventsOn: vi.fn(),
  EventsOff: vi.fn(),
  ClipboardGetText: vi.fn(() => Promise.resolve('')),
  BrowserOpenURL: vi.fn(),
}))
runtime.EventsOn.mockImplementation((name: string, cb: (data: unknown) => void) => {
  runtime.handlers.set(name, cb)
  return vi.fn()
})

vi.mock('../../wailsjs/runtime/runtime', () => runtime)

const app = vi.hoisted(() => ({
  GetRunStatus: vi.fn(),
  GetJobRows: vi.fn(),
  ResetRun: vi.fn(() => Promise.resolve()),
  CancelRun: vi.fn(() => Promise.resolve()),
}))

vi.mock('../../wailsjs/go/wailsapp/App', () => app)

function baseRow(overrides: Partial<JobRow> = {}): JobRow {
  return {
    index: 1,
    directory: '',
    jobName: 'job1',
    tarStatus: 'pending',
    uploadStatus: 'pending',
    uploadProgress: 0,
    createStatus: 'pending',
    submitStatus: 'pending',
    status: 'running',
    jobId: '',
    error: '',
    ...overrides,
  }
}

describe('mergePolledJobRow', () => {
  it('does not downgrade an in-progress upload back to pending when progress is visible', () => {
    // Simulate an event-updated row: upload is active, percentage showing.
    const existing = baseRow({ uploadStatus: 'in_progress', uploadProgress: 30 })
    // Polled row: backend state manager still shows "pending" because
    // UploadStatus is only persisted on terminal success/failure.
    const polled = baseRow({ uploadStatus: 'pending', uploadProgress: 0 })

    const merged = mergePolledJobRow(existing, polled)

    expect(merged.uploadStatus).toBe('in_progress')
    expect(merged.uploadProgress).toBeGreaterThan(0)
  })

  it('accepts a polled terminal success update over an in-progress row', () => {
    const existing = baseRow({ uploadStatus: 'in_progress', uploadProgress: 90 })
    const polled = baseRow({ uploadStatus: 'success', uploadProgress: 1.0 })

    const merged = mergePolledJobRow(existing, polled)

    expect(merged.uploadStatus).toBe('success')
    expect(merged.uploadProgress).toBe(100) // polled fraction 1.0 × 100
  })

  it('accepts a polled terminal failed update over an in-progress row', () => {
    const existing = baseRow({ uploadStatus: 'in_progress', uploadProgress: 50 })
    const polled = baseRow({ uploadStatus: 'failed', error: 'boom' })

    const merged = mergePolledJobRow(existing, polled)

    expect(merged.uploadStatus).toBe('failed')
    expect(merged.error).toBe('boom')
  })

  it('takes a row it has not seen as polled, its fraction as a percentage', () => {
    const polled = baseRow({ uploadStatus: 'in_progress', uploadProgress: 0.5 })
    expect(mergePolledJobRow(undefined, polled)).toEqual({ ...polled, uploadProgress: 50 })
  })

  it('does not block pending-over-pending (no spurious guard)', () => {
    const existing = baseRow({ uploadStatus: 'pending', uploadProgress: 0 })
    const polled = baseRow({ uploadStatus: 'pending', uploadProgress: 0 })
    const merged = mergePolledJobRow(existing, polled)
    expect(merged.uploadStatus).toBe('pending')
  })
})

// A job the platform may or may not hold: tar and upload succeeded, the create
// call was answered ambiguously, and the ambiguity text sits in the row's error.
function unconfirmedRow(jobName: string): JobRow {
  return baseRow({
    jobName,
    tarStatus: 'completed',
    uploadStatus: 'completed',
    createStatus: 'indeterminate',
    submitStatus: 'indeterminate',
    error: 'job may exist: the platform accepted the request but the answer was lost',
  })
}

// What a poll taken while the create call was still outstanding leaves behind:
// the state file said 'creating', and the answer arrived after the snapshot.
function staleCreatingRow(jobName: string, overrides: Partial<JobRow> = {}): JobRow {
  return baseRow({
    jobName,
    tarStatus: 'completed',
    uploadStatus: 'completed',
    createStatus: 'creating',
    submitStatus: 'creating',
    ...overrides,
  })
}

function doneRow(jobName: string): JobRow {
  return baseRow({
    jobName,
    tarStatus: 'completed',
    uploadStatus: 'completed',
    createStatus: 'completed',
    submitStatus: 'completed',
    status: 'completed',
  })
}

function completeEvent(overrides: Record<string, unknown> = {}) {
  return {
    timestamp: '',
    totalJobs: 2,
    successJobs: 0,
    failedJobs: 0,
    unconfirmedJobs: 0,
    durationMs: 1000,
    ...overrides,
  }
}

// A poll whose two bindings answer only when the test says so, so that a run
// can finish, be cancelled or be replaced while the poll is outstanding.
function deferredPoll() {
  let resolveStatus!: (value: unknown) => void
  let resolveRows!: (value: unknown) => void
  app.GetRunStatus.mockReturnValue(new Promise((r) => { resolveStatus = r }))
  app.GetJobRows.mockReturnValue(new Promise((r) => { resolveRows = r }))
  return {
    answer: async (status: unknown, rows: JobRow[]) => {
      resolveStatus(status)
      resolveRows(rows)
      // Let the poll's continuation run to completion.
      for (let i = 0; i < 10; i++) await Promise.resolve()
    },
  }
}

// What GetRunStatus reported while the run was still going.
const runningStatus = {
  state: 'running',
  totalJobs: 1,
  successJobs: 0,
  failedJobs: 0,
  unconfirmedJobs: 1,
  durationMs: 500,
}

afterEach(() => {
  useRunStore.getState().stopPolling()
  useRunStore.setState({
    activeRun: null,
    completedRuns: [],
    queuedJob: null,
    queueStatus: null,
    _eventListenersSetup: false,
    _pollInterval: null,
  })
  runtime.handlers.clear()
  vi.clearAllMocks()
  vi.useRealTimers()
})

describe('isUnconfirmedRow', () => {
  it('is true for a create the platform never answered', () => {
    expect(isUnconfirmedRow(unconfirmedRow('job_1'))).toBe(true)
  })

  it('is false for a row that carries a job id', () => {
    expect(isUnconfirmedRow(staleCreatingRow('job_1', { jobId: 'job-abc' }))).toBe(false)
  })

  it('is false once the create call has been answered either way', () => {
    expect(isUnconfirmedRow(staleCreatingRow('job_1', { createStatus: 'completed' }))).toBe(false)
    expect(isUnconfirmedRow(staleCreatingRow('job_2', { createStatus: 'failed' }))).toBe(false)
  })
})

describe('runStore finalization: completion event', () => {
  it('records a batch whose creations were never confirmed as unconfirmed, not completed', () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_1', 'pur', 2, [unconfirmedRow('job_1'), unconfirmedRow('job_2')])

    runtime.handlers.get('interlink:complete')!(
      completeEvent({ totalJobs: 2, unconfirmedJobs: 2 })
    )

    const { activeRun, completedRuns } = useRunStore.getState()
    expect(completedRuns[0].finalStatus).toBe('unconfirmed')
    expect(completedRuns[0].unconfirmedJobs).toBe(2)
    expect(completedRuns[0].failedJobs).toBe(0)
    expect(activeRun?.status).toBe('unconfirmed')
  })

  it('leaves an ordinary run completed', () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_2', 'pur', 2, [doneRow('job_1'), doneRow('job_2')])

    runtime.handlers.get('interlink:complete')!(
      completeEvent({ totalJobs: 2, successJobs: 2 })
    )

    const { completedRuns } = useRunStore.getState()
    expect(completedRuns[0].finalStatus).toBe('completed')
    expect(completedRuns[0].unconfirmedJobs).toBe(0)
  })

  it('records a create-only run the backend counted as a success as completed', () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    // Create succeeded and submission was skipped without a submit-stage event,
    // so the row's submit status is still the poll's stale 'creating'.
    store.registerRun('run_7', 'pur', 1, [
      staleCreatingRow('job_1', { createStatus: 'completed', jobId: 'job-abc' }),
    ])

    runtime.handlers.get('interlink:complete')!(
      completeEvent({ totalJobs: 1, successJobs: 1, failedJobs: 0, unconfirmedJobs: 0 })
    )

    const { activeRun, completedRuns } = useRunStore.getState()
    expect(completedRuns[0].finalStatus).toBe('completed')
    expect(completedRuns[0].completedJobs).toBe(1)
    expect(completedRuns[0].unconfirmedJobs).toBe(0)
    expect(activeRun?.status).toBe('completed')
  })

  it('counts a definite create rejection as the failure the backend reported', () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_8', 'pur', 1, [
      staleCreatingRow('job_1', { createStatus: 'failed', error: 'create rejected' }),
    ])

    runtime.handlers.get('interlink:complete')!(
      completeEvent({ totalJobs: 1, successJobs: 0, failedJobs: 1, unconfirmedJobs: 0 })
    )

    const [run] = useRunStore.getState().completedRuns
    expect(run.finalStatus).toBe('failed')
    expect(run.failedJobs).toBe(1)
    expect(run.unconfirmedJobs).toBe(0)
  })

  it('counts the rows when the backend does not report the unconfirmed field', () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_9', 'pur', 2, [unconfirmedRow('job_1'), unconfirmedRow('job_2')])

    // An older backend: the event carries no unconfirmed count at all.
    runtime.handlers.get('interlink:complete')!({
      timestamp: '', totalJobs: 2, successJobs: 0, failedJobs: 0, durationMs: 1000,
    })

    const [run] = useRunStore.getState().completedRuns
    expect(run.finalStatus).toBe('unconfirmed')
    expect(run.unconfirmedJobs).toBe(2)
  })

  it('counts a definite create rejection as a failure when the event omits the counts', () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_10', 'pur', 1, [
      staleCreatingRow('job_1', { createStatus: 'failed', error: 'create rejected' }),
    ])

    // An older backend: the event reports on a run but carries no counts.
    runtime.handlers.get('interlink:complete')!({ timestamp: '', totalJobs: 1, durationMs: 1000 })

    const [run] = useRunStore.getState().completedRuns
    expect(run.finalStatus).toBe('failed')
    expect(run.failedJobs).toBe(1)
    expect(run.unconfirmedJobs).toBe(0)
  })

  // No state change is sent for a job that failed before its pipeline began.
  it('takes the reason of a failure from the backend\'s rows', async () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_11', 'single', 1, [baseRow({ index: 0 })])
    app.GetJobRows.mockResolvedValue([baseRow({ submitStatus: 'failed', error: 'FAKE: no API key' })])

    runtime.handlers.get('interlink:complete')!(completeEvent({ totalJobs: 1, failedJobs: 1 }))

    const failed = [expect.objectContaining({ index: 0, submitStatus: 'failed', error: 'FAKE: no API key' })]
    await vi.waitFor(() => expect(useRunStore.getState().activeRun?.jobRows).toEqual(failed))
    expect(useRunStore.getState().completedRuns[0].jobRows).toEqual(failed)
  })

  // The event of a run that fails at once can overtake the answer to its start.
  it('leaves the rows of a run that was over before alone', async () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_12', 'pur', 1, [baseRow()])
    for (const error of ['FAKE: run_12', 'FAKE: the next run']) {
      app.GetJobRows.mockResolvedValue([baseRow({ submitStatus: 'failed', error })])
      runtime.handlers.get('interlink:complete')!(completeEvent({ totalJobs: 1, failedJobs: 1 }))
      for (let i = 0; i < 10; i++) await Promise.resolve()
    }

    expect(useRunStore.getState().completedRuns.map((r) => r.jobRows[0].error)).toEqual(['FAKE: run_12'])
  })

  it('keeps reporting a failed run as failed', () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_3', 'pur', 2, [
      unconfirmedRow('job_1'),
      baseRow({ jobName: 'job_2', submitStatus: 'failed', error: 'create rejected' }),
    ])

    runtime.handlers.get('interlink:complete')!(
      completeEvent({ totalJobs: 2, failedJobs: 1, unconfirmedJobs: 1 })
    )

    expect(useRunStore.getState().completedRuns[0].finalStatus).toBe('failed')
  })
})

// A run that never began, or that stopped on the way, leaves jobs pending.
describe('runStore finalization: jobs the backend gives no end for', () => {
  const pending = [baseRow({ jobName: 'job_1' }), baseRow({ jobName: 'job_2' })]

  it.each([
    ['whose jobs are still pending', { totalJobs: 2, successJobs: 0 }],
    ['with one job of two done', { totalJobs: 2, successJobs: 1 }],
    ['it knows nothing about', { totalJobs: 0, successJobs: 0 }],
  ])('does not call an idle poll of a run %s a completion', async (_, counts) => {
    app.GetJobRows.mockResolvedValue(pending)
    app.GetRunStatus.mockResolvedValue({ state: 'idle', failedJobs: 0, unconfirmedJobs: 0, ...counts })

    useRunStore.getState().registerRun('run_i', 'pur', 2, pending)
    useRunStore.getState().startPolling(60_000)

    await vi.waitFor(() => expect(useRunStore.getState().completedRuns).toHaveLength(1))
    expect(useRunStore.getState().completedRuns[0].finalStatus).toBe('interrupted')
    expect(useRunStore.getState().activeRun?.status).toBe('interrupted')
  })

  it('nor a completion event that leaves them out', () => {
    useRunStore.getState().setupEventListeners()
    useRunStore.getState().registerRun('run_i', 'pur', 2, pending)
    runtime.handlers.get('interlink:complete')!(completeEvent({ totalJobs: 2 }))

    expect(useRunStore.getState().completedRuns[0].finalStatus).toBe('interrupted')
  })
})

// Archiving cannot be interrupted, so a pipeline can take long to stop, and a
// creation in flight at the cancel is answered meanwhile.
describe('runStore finalization: a cancel', () => {
  const cancelWhileCreating = async () => {
    vi.useFakeTimers()
    app.GetRunStatus.mockResolvedValue({ state: 'running' })
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_x', 'pur', 3, ['job_1', 'job_2', 'job_3'].map((jobName) => baseRow({ jobName })))
    void store.cancelRun()
    await vi.advanceTimersByTimeAsync(30_000)
    expect(useRunStore.getState().activeRun?.status).toBe('cancelled')
  }

  it('keeps what became of each job, however late the pipeline stops', async () => {
    await cancelWhileCreating()
    app.GetJobRows.mockResolvedValue([doneRow('job_1'), unconfirmedRow('job_2'), baseRow({ jobName: 'job_3' })])
    app.GetRunStatus.mockResolvedValue({ state: 'idle' })
    runtime.handlers.get('interlink:complete')!(completeEvent({ totalJobs: 3, successJobs: 1, unconfirmedJobs: 1 }))
    await vi.advanceTimersByTimeAsync(10_000)

    const { activeRun, completedRuns } = useRunStore.getState()
    expect(completedRuns).toHaveLength(1)
    expect(completedRuns[0].finalStatus).toBe('cancelled')
    expect(activeRun?.status).toBe('cancelled')
    for (const run of [activeRun, completedRuns[0]]) {
      expect(run).toMatchObject({ completedJobs: 1, failedJobs: 0, unconfirmedJobs: 1 })
      expect(run!.jobRows.map((r) => r.submitStatus)).toEqual(['completed', 'indeterminate', 'pending'])
    }
  })

  // Reset under it, the backend takes its end for that of a run started since.
  it('leaves the backend alone when its page is left before, and has its counts all the same', async () => {
    await cancelWhileCreating()
    await useRunStore.getState().clearActiveRun()
    runtime.handlers.get('interlink:complete')!(completeEvent({ totalJobs: 3, successJobs: 1, unconfirmedJobs: 1 }))

    expect(app.ResetRun).not.toHaveBeenCalled()
    expect(useRunStore.getState().completedRuns).toHaveLength(1)
    expect(useRunStore.getState().completedRuns[0]).toMatchObject({ completedJobs: 1, unconfirmedJobs: 1, finalStatus: 'cancelled' })
  })
})

describe('runStore finalization: polling fallback', () => {
  it('records an unconfirmed run when the completion event never arrives', async () => {
    const rows = [unconfirmedRow('job_1'), unconfirmedRow('job_2')]
    app.GetJobRows.mockResolvedValue(rows)
    app.GetRunStatus.mockResolvedValue({
      state: 'unconfirmed',
      totalJobs: 2,
      successJobs: 0,
      failedJobs: 0,
      unconfirmedJobs: 2,
      durationMs: 1000,
    })

    useRunStore.getState().registerRun('run_4', 'pur', 2, rows)
    useRunStore.getState().startPolling(60_000)

    await vi.waitFor(() => expect(useRunStore.getState().completedRuns).toHaveLength(1))
    const [run] = useRunStore.getState().completedRuns
    expect(run.finalStatus).toBe('unconfirmed')
    expect(run.unconfirmedJobs).toBe(2)
    expect(run.failedJobs).toBe(0)
  })

  it('does not call an idle poll over unconfirmed rows a completion', async () => {
    const rows = [unconfirmedRow('job_1'), doneRow('job_2')]
    app.GetJobRows.mockResolvedValue(rows)
    app.GetRunStatus.mockResolvedValue({
      state: 'idle',
      totalJobs: 2,
      successJobs: 1,
      failedJobs: 0,
      unconfirmedJobs: 1,
      durationMs: 1000,
    })

    useRunStore.getState().registerRun('run_6', 'pur', 2, rows)
    useRunStore.getState().startPolling(60_000)

    await vi.waitFor(() => expect(useRunStore.getState().completedRuns).toHaveLength(1))
    expect(useRunStore.getState().completedRuns[0].finalStatus).toBe('unconfirmed')
  })

  it('respects a backend failure count over a stale creating row', async () => {
    const rows = [staleCreatingRow('job_1', { error: 'create rejected' })]
    app.GetJobRows.mockResolvedValue(rows)
    app.GetRunStatus.mockResolvedValue({
      state: 'failed',
      totalJobs: 1,
      successJobs: 0,
      failedJobs: 1,
      unconfirmedJobs: 0,
      durationMs: 1000,
    })

    useRunStore.getState().registerRun('run_7p', 'pur', 1, rows)
    useRunStore.getState().startPolling(60_000)

    await vi.waitFor(() => expect(useRunStore.getState().completedRuns).toHaveLength(1))
    const [run] = useRunStore.getState().completedRuns
    expect(run.finalStatus).toBe('failed')
    expect(run.failedJobs).toBe(1)
    expect(run.unconfirmedJobs).toBe(0)
  })

  it('counts the rows when the engine reports on no run at all', async () => {
    const rows = [unconfirmedRow('job_1')]
    app.GetJobRows.mockResolvedValue(rows)
    // What GetRunStatus returns with no engine or nothing loaded: zeros that
    // report on nothing, not a run whose counts are all zero.
    app.GetRunStatus.mockResolvedValue({
      state: 'idle',
      totalJobs: 0,
      successJobs: 0,
      failedJobs: 0,
      unconfirmedJobs: 0,
      durationMs: 0,
    })

    useRunStore.getState().registerRun('run_9p', 'pur', 1, rows)
    useRunStore.getState().startPolling(60_000)

    await vi.waitFor(() => expect(useRunStore.getState().completedRuns).toHaveLength(1))
    expect(useRunStore.getState().completedRuns[0].finalStatus).toBe('unconfirmed')
  })

  it('counts the rows when the poll does not report the unconfirmed field', async () => {
    const rows = [unconfirmedRow('job_1')]
    app.GetJobRows.mockResolvedValue(rows)
    app.GetRunStatus.mockResolvedValue({
      state: 'idle',
      totalJobs: 1,
      successJobs: 0,
      failedJobs: 0,
      durationMs: 1000,
    })

    useRunStore.getState().registerRun('run_8p', 'pur', 1, rows)
    useRunStore.getState().startPolling(60_000)

    await vi.waitFor(() => expect(useRunStore.getState().completedRuns).toHaveLength(1))
    const [run] = useRunStore.getState().completedRuns
    expect(run.finalStatus).toBe('unconfirmed')
    expect(run.unconfirmedJobs).toBe(1)
  })

  it('counts a definite create rejection as a failure when the engine reports on no run', async () => {
    // Stale 'creating' submit status, tar and upload done, and a create call the
    // platform answered with a rejection: neither completed, nor unconfirmed.
    const rows = [staleCreatingRow('job_1', { createStatus: 'failed', error: 'create rejected' })]
    app.GetJobRows.mockResolvedValue(rows)
    app.GetRunStatus.mockResolvedValue({
      state: 'idle',
      totalJobs: 0,
      successJobs: 0,
      failedJobs: 0,
      unconfirmedJobs: 0,
      durationMs: 0,
    })

    useRunStore.getState().registerRun('run_10p', 'pur', 1, rows)
    useRunStore.getState().startPolling(60_000)

    await vi.waitFor(() => expect(useRunStore.getState().completedRuns).toHaveLength(1))
    const [run] = useRunStore.getState().completedRuns
    expect(run.finalStatus).toBe('failed')
    expect(run.failedJobs).toBe(1)
    expect(run.unconfirmedJobs).toBe(0)
  })

  it('leaves an ordinary idle run completed', async () => {
    const rows = [doneRow('job_1'), doneRow('job_2')]
    app.GetJobRows.mockResolvedValue(rows)
    app.GetRunStatus.mockResolvedValue({
      state: 'completed',
      totalJobs: 2,
      successJobs: 2,
      failedJobs: 0,
      unconfirmedJobs: 0,
      durationMs: 1000,
    })

    useRunStore.getState().registerRun('run_5', 'pur', 2, rows)
    useRunStore.getState().startPolling(60_000)

    await vi.waitFor(() => expect(useRunStore.getState().completedRuns).toHaveLength(1))
    expect(useRunStore.getState().completedRuns[0].finalStatus).toBe('completed')
  })
})

describe('runStore polling: a poll still outstanding when the run ends', () => {
  it('leaves the counts the completion event finalized alone', async () => {
    // The rows are the snapshot taken while the create call was outstanding;
    // the completion event carries the answer to it.
    const stale = [staleCreatingRow('job_1')]
    const poll = deferredPoll()

    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_c1', 'pur', 1, stale)
    store.startPolling(60_000)

    runtime.handlers.get('interlink:complete')!(
      completeEvent({ totalJobs: 1, successJobs: 1, failedJobs: 0, unconfirmedJobs: 0 })
    )
    expect(useRunStore.getState().activeRun?.completedJobs).toBe(1)

    await poll.answer(runningStatus, stale)

    const run = useRunStore.getState().activeRun!
    expect(run.status).toBe('completed')
    expect(run.completedJobs).toBe(1)
    expect(run.unconfirmedJobs).toBe(0)
  })

  it('leaves the counts of a failed run alone', async () => {
    const stale = [staleCreatingRow('job_1', { error: 'create rejected' })]
    const poll = deferredPoll()

    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_c2', 'pur', 1, stale)
    store.startPolling(60_000)

    runtime.handlers.get('interlink:complete')!(
      completeEvent({ totalJobs: 1, successJobs: 0, failedJobs: 1, unconfirmedJobs: 0 })
    )

    await poll.answer(runningStatus, stale)

    const run = useRunStore.getState().activeRun!
    expect(run.status).toBe('failed')
    expect(run.failedJobs).toBe(1)
    expect(run.unconfirmedJobs).toBe(0)
  })

  it('does not take a cancelled run back to the snapshot it was cancelled from', async () => {
    // Cancel waits five seconds for the completion event; fake timers keep that
    // wait out of the test without leaving it pending afterwards.
    vi.useFakeTimers()
    const before = [baseRow({ jobName: 'job_1' }), baseRow({ jobName: 'job_2' })]
    const poll = deferredPoll()

    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_c3', 'pur', 2, before)
    store.startPolling(60_000)

    // The first job finishes after the poll was issued, then the user cancels.
    runtime.handlers.get('interlink:state_change')!({
      timestamp: '', jobName: 'job_1', oldStatus: 'creating', newStatus: 'completed',
      stage: 'submit', jobId: 'job-1', uploadProgress: 0,
    })
    expect(useRunStore.getState().activeRun?.completedJobs).toBe(1)
    void store.cancelRun()
    expect(useRunStore.getState().activeRun?.status).toBe('cancelled')

    await poll.answer(runningStatus, before)

    const run = useRunStore.getState().activeRun!
    expect(run.status).toBe('cancelled')
    expect(run.completedJobs).toBe(1)
    expect(run.jobRows[0].submitStatus).toBe('completed')
  })

  it('does not apply the snapshot of a run that another run has replaced', async () => {
    const stale = [staleCreatingRow('job_a')]
    const poll = deferredPoll()

    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_a', 'pur', 1, stale)
    store.startPolling(60_000)

    runtime.handlers.get('interlink:complete')!(
      completeEvent({ totalJobs: 1, successJobs: 1, failedJobs: 0, unconfirmedJobs: 0 })
    )
    store.registerRun('run_b', 'pur', 1, [baseRow({ jobName: 'job_b' })])

    await poll.answer(runningStatus, stale)

    const run = useRunStore.getState().activeRun!
    expect(run.runId).toBe('run_b')
    expect(run.jobRows.map((r) => r.jobName)).toEqual(['job_b'])
    expect(run.unconfirmedJobs).toBe(0)
  })
})

// A job whose create call the platform answered with a rejection.
function rejectedRow(jobName: string): JobRow {
  return baseRow({
    jobName,
    tarStatus: 'completed',
    uploadStatus: 'completed',
    createStatus: 'failed',
    error: 'FAKE create rejected',
  })
}

describe('runStore: a rejected creation counts as failed before the run ends', () => {
  it('when the state change arrives', () => {
    const store = useRunStore.getState()
    store.setupEventListeners()
    store.registerRun('run_r1', 'pur', 1, [baseRow()])

    runtime.handlers.get('interlink:state_change')!({ jobName: 'job1', stage: 'create', newStatus: 'failed' })

    expect(useRunStore.getState().activeRun!.failedJobs).toBe(1)
  })

  it('when a poll taken before the answer arrives', async () => {
    app.GetRunStatus.mockResolvedValue(runningStatus)
    app.GetJobRows.mockResolvedValue([staleCreatingRow('job1')])

    useRunStore.getState().registerRun('run_r2', 'pur', 1, [{ ...rejectedRow('job1'), index: 0 }])
    useRunStore.getState().startPolling(60_000)

    await vi.waitFor(() => expect(useRunStore.getState().activeRun!.failedJobs).toBe(1))
  })

  it('when a cancelled run is finalized', async () => {
    vi.useFakeTimers()
    app.GetRunStatus.mockResolvedValue({ state: 'idle', totalJobs: 0 })
    useRunStore.getState().registerRun('run_r3', 'pur', 1, [rejectedRow('job1')])

    const cancelled = useRunStore.getState().cancelRun()
    await vi.advanceTimersByTimeAsync(5000)
    await cancelled

    expect(useRunStore.getState().completedRuns[0].failedJobs).toBe(1)
  })
})

// A scan names Run_1_coarse and Run_1_fine alike, and a jobs file can name any
// two jobs alike. State changes say no more than the name.
it('runStore keeps two jobs of one name apart', async () => {
  const store = useRunStore.getState()
  store.setupEventListeners()
  store.registerRun('run_n', 'pur', 2, ['/Run_1_coarse', '/Run_1_fine'].map((directory, index) => baseRow({ index, directory })))
  runtime.handlers.get('interlink:state_change')!({ jobName: 'job1', stage: 'create', newStatus: 'failed', errorMessage: 'FAKE: rejected' })
  app.GetJobRows.mockResolvedValue([
    { ...doneRow('job1'), directory: '/Run_1_coarse', jobId: 'AbCdEf' },
    baseRow({ index: 2, directory: '/Run_1_fine', submitStatus: 'failed', error: 'FAKE: rejected' }),
  ])
  runtime.handlers.get('interlink:complete')!(completeEvent({ totalJobs: 2, successJobs: 1, failedJobs: 1 }))

  await vi.waitFor(() => expect(useRunStore.getState().completedRuns[0].jobRows).toMatchObject([
    { index: 0, directory: '/Run_1_coarse', jobId: 'AbCdEf', createStatus: 'completed', submitStatus: 'completed', error: '' },
    { index: 1, directory: '/Run_1_fine', jobId: '', createStatus: 'pending', submitStatus: 'failed', error: 'FAKE: rejected' },
  ]))
})

// GetJobRows numbers the jobs from 1; the window that started the run numbers
// its rows from 0, and the table shows either as "#1".
describe('runStore: a window that reconnects to a running run', () => {
  const numbersShown = () => {
    cleanup()
    render(createElement(JobsTable, { jobs: useRunStore.getState().activeRun!.jobRows }))
    return screen.getAllByRole('row').slice(1).map((r) => r.firstElementChild!.textContent)
  }
  const rows = [baseRow({ index: 1, jobName: 'job_1' }), baseRow({ index: 2, jobName: 'job_2' })]

  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
  })

  it.each([
    ['are there when it reconnects', rows],
    ['appear with a later poll', []],
  ])('numbers its first job 1 when the rows %s', async (_, atReconnect) => {
    vi.stubGlobal('localStorage', {
      getItem: () => JSON.stringify({ runId: 'run_1', runType: 'pur', startTime: 0, totalJobs: 2 }),
    })
    app.GetRunStatus.mockResolvedValue(runningStatus)
    app.GetJobRows.mockResolvedValue(rows).mockResolvedValueOnce(atReconnect)

    await useRunStore.getState().recoverFromRestart()
    await vi.waitFor(() => expect(useRunStore.getState().activeRun!.jobRows).toHaveLength(2))

    expect(numbersShown()).toEqual(['1', '2'])
  })
})
