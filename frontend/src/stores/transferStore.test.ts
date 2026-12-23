import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { wailsapp } from '../../wailsjs/go/models'
import { useTransferStore, classifyError, byLatestEnd, BATCH_PAGE_SIZE, type Enumeration, type TransferTask } from './transferStore'

// The shared setup mock doesn't carry the batch/daemon bindings this store uses,
// so this file declares its own; it overrides the setup mock for this module.
vi.mock('../../wailsjs/go/wailsapp/App', () => ({
  GetTransferBatches: vi.fn(() => Promise.resolve([])),
  GetUngroupedTransferTasks: vi.fn(() => Promise.resolve([])),
  GetBatchTasks: vi.fn(() => Promise.resolve([])),
  GetDaemonTransferSnapshot: vi.fn(() => Promise.resolve(null)),
  GetTransferStats: vi.fn(() => Promise.resolve({
    queued: 0, initializing: 0, active: 0, paused: 0,
    completed: 0, failed: 0, cancelled: 0, total: 0,
  })),
  ClearCompletedTransfers: vi.fn(() => Promise.resolve()),
  RetryTransfer: vi.fn(),
  CancelTransfer: vi.fn(),
  CancelBatch: vi.fn(),
  CancelDaemonTransfer: vi.fn(),
  CancelDaemonBatch: vi.fn(),
}))

import * as App from '../../wailsjs/go/wailsapp/App'

function taskDTO(overrides: Record<string, unknown> = {}): wailsapp.TransferTaskDTO {
  return {
    id: 'task-1',
    type: 'upload',
    state: 'active',
    name: 'file.dat',
    source: '/src/file.dat',
    dest: 'folder-1',
    size: 1024,
    progress: 0,
    speed: 0,
    error: '',
    sourceLabel: '',
    batchID: '',
    batchLabel: '',
    createdAt: '',
    startedAt: '',
    completedAt: '',
    ...overrides,
  } as unknown as wailsapp.TransferTaskDTO
}

function batchDTO(overrides: Record<string, unknown> = {}): wailsapp.TransferBatchDTO {
  return {
    batchID: 'batch-1',
    batchLabel: 'Upload',
    direction: 'upload',
    sourceLabel: '',
    total: 1,
    queued: 0,
    active: 1,
    completed: 0,
    failed: 0,
    cancelled: 0,
    totalBytes: 1024,
    progress: 0,
    speed: 0,
    totalKnown: true,
    ...overrides,
  } as unknown as wailsapp.TransferBatchDTO
}

function enumeration(overrides: Partial<Enumeration> = {}): Enumeration {
  return {
    id: 'enum-1',
    folderName: 'data',
    direction: 'upload',
    foldersFound: 0,
    filesFound: 0,
    bytesFound: 0,
    isComplete: true,
    lastEventAt: Date.now(),
    completedAt: Date.now(),
    ...overrides,
  }
}

// Drain the microtask queue so an in-flight tick finishes and arms its next
// timer. advanceTimersByTimeAsync moves the clock before those microtasks run,
// so a timer armed afterwards would sit 500ms in the (already advanced) future
// and never fire.
async function settle() {
  for (let i = 0; i < 20; i++) await Promise.resolve()
}

// Run n further poll ticks, letting each settle before the clock moves again.
async function advanceTicks(n: number, intervalMs = 500) {
  await settle()
  for (let i = 0; i < n; i++) {
    await vi.advanceTimersByTimeAsync(intervalMs)
    await settle()
  }
}

function reset() {
  useTransferStore.getState().stopPolling()
  useTransferStore.setState({
    tasks: [],
    batches: [],
    enumerations: [],
    expandedBatches: new Set<string>(),
    batchTasks: new Map(),
    batchEpochs: new Map(),
    batchStatusFilter: new Map(),
    actionError: null,
  })
}

// clearAllMocks keeps implementations, so a test that installs a pending or
// custom resolution would leak it into the next one. Re-establish the defaults.
beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(App.GetTransferBatches).mockResolvedValue([])
  vi.mocked(App.GetUngroupedTransferTasks).mockResolvedValue([])
  vi.mocked(App.GetBatchTasks).mockResolvedValue([])
  vi.mocked(App.GetDaemonTransferSnapshot).mockResolvedValue(
    null as unknown as wailsapp.DaemonTransferSnapshotDTO
  )
  vi.mocked(App.GetTransferStats).mockResolvedValue({
    queued: 0, initializing: 0, active: 0, paused: 0,
    completed: 0, failed: 0, cancelled: 0, total: 0,
  } as unknown as wailsapp.TransferStatsDTO)
  reset()
})

afterEach(() => {
  reset()
  vi.useRealTimers()
})

describe('transferStore polling', () => {
  it('does not start another tick while the previous one is still in flight', async () => {
    vi.useFakeTimers()
    let releaseBatches: (v: wailsapp.TransferBatchDTO[]) => void = () => {}
    vi.mocked(App.GetTransferBatches).mockImplementation(
      () => new Promise(resolve => { releaseBatches = resolve })
    )

    useTransferStore.getState().startPolling(500)

    // The first tick runs immediately.
    expect(App.GetTransferBatches).toHaveBeenCalledTimes(1)
    expect(App.GetTransferStats).toHaveBeenCalledTimes(1)
    expect(App.GetUngroupedTransferTasks).toHaveBeenCalledTimes(1)

    // Four intervals elapse while that tick is still pending. Nothing may fire:
    // the next tick is armed only once the current one settles.
    await vi.advanceTimersByTimeAsync(2000)
    expect(App.GetTransferBatches).toHaveBeenCalledTimes(1)
    expect(App.GetTransferStats).toHaveBeenCalledTimes(1)

    releaseBatches([])
    await vi.advanceTimersByTimeAsync(0)
    // Settling alone doesn't fire the next tick; it waits out the interval.
    expect(App.GetTransferBatches).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(500)
    expect(App.GetTransferBatches).toHaveBeenCalledTimes(2)
  })

  it('stops re-arming after stopPolling', async () => {
    vi.useFakeTimers()
    useTransferStore.getState().startPolling(500)
    await advanceTicks(1)
    expect(App.GetTransferStats).toHaveBeenCalledTimes(2)

    useTransferStore.getState().stopPolling()
    await advanceTicks(10)
    expect(App.GetTransferStats).toHaveBeenCalledTimes(2)
    expect(useTransferStore.getState().isPolling).toBe(false)
  })

  it('startPolling is a no-op while already polling', async () => {
    vi.useFakeTimers()
    useTransferStore.getState().startPolling(500)
    useTransferStore.getState().startPolling(500)
    expect(App.GetTransferStats).toHaveBeenCalledTimes(1)
    await advanceTicks(1)
    expect(App.GetTransferStats).toHaveBeenCalledTimes(2)
  })

  it('refreshes expanded batch pages every fourth tick, not every tick', async () => {
    vi.useFakeTimers()
    useTransferStore.setState({ expandedBatches: new Set(['batch-1']) })

    useTransferStore.getState().startPolling(500)
    await advanceTicks(0)
    // Tick 1: batch counters refresh, the page does not.
    expect(App.GetTransferBatches).toHaveBeenCalledTimes(1)
    expect(App.GetBatchTasks).not.toHaveBeenCalled()

    // Ticks 2, 3 — still no page refresh.
    await advanceTicks(2)
    expect(App.GetTransferBatches).toHaveBeenCalledTimes(3)
    expect(App.GetBatchTasks).not.toHaveBeenCalled()

    // Tick 4 refreshes the page.
    await advanceTicks(1)
    expect(App.GetTransferBatches).toHaveBeenCalledTimes(4)
    expect(App.GetBatchTasks).toHaveBeenCalledTimes(1)
    expect(App.GetBatchTasks).toHaveBeenCalledWith('batch-1', 0, BATCH_PAGE_SIZE, '')
  })

  it('expanding a batch fetches its first page immediately', () => {
    useTransferStore.getState().toggleBatchExpanded('batch-1')
    expect(App.GetBatchTasks).toHaveBeenCalledWith('batch-1', 0, BATCH_PAGE_SIZE, '')
  })
})

describe('transferStore fetch namespaces', () => {
  it('a local task fetch keeps daemon rows', async () => {
    useTransferStore.setState({
      tasks: [{
        ...taskDTO({ id: 'daemon-task', sourceLabel: 'Daemon' }),
        speedFormatted: '',
        etaFormatted: '',
      }],
    })
    vi.mocked(App.GetUngroupedTransferTasks).mockResolvedValue([taskDTO({ id: 'local-task' })])

    await useTransferStore.getState().fetchUngroupedTasks()

    expect(useTransferStore.getState().tasks.map(t => t.id)).toEqual(['local-task', 'daemon-task'])
  })

  it('a batch fetch keeps daemon batches', async () => {
    useTransferStore.setState({
      batches: [{
        ...batchDTO({ batchID: 'daemon-batch', sourceLabel: 'Daemon' }),
        totalKnown: true, filesPerSec: 0, etaSeconds: -1,
        discoveredTotal: 0, discoveredBytes: 0, startedAtUnix: 0,
        skipped: 0, cancelRequested: false,
      }],
    })
    vi.mocked(App.GetTransferBatches).mockResolvedValue([batchDTO({ batchID: 'local-batch' })])

    await useTransferStore.getState().fetchBatches(false)

    expect(useTransferStore.getState().batches.map(b => b.batchID)).toEqual(['local-batch', 'daemon-batch'])
  })

  it('a daemon snapshot keeps local rows and batches', async () => {
    vi.mocked(App.GetUngroupedTransferTasks).mockResolvedValue([taskDTO({ id: 'local-task' })])
    vi.mocked(App.GetTransferBatches).mockResolvedValue([batchDTO({ batchID: 'local-batch' })])
    await useTransferStore.getState().fetchUngroupedTasks()
    await useTransferStore.getState().fetchBatches(false)

    vi.mocked(App.GetDaemonTransferSnapshot).mockResolvedValue({
      tasks: [{ id: 'daemon-task', sourceLabel: 'Daemon', batchId: 'daemon-batch' }],
      batches: [{ batchId: 'daemon-batch', sourceLabel: 'Daemon' }],
    } as unknown as wailsapp.DaemonTransferSnapshotDTO)

    await useTransferStore.getState().fetchDaemonSnapshot()

    expect(useTransferStore.getState().tasks.map(t => t.id)).toEqual(['local-task', 'daemon-task'])
    expect(useTransferStore.getState().batches.map(b => b.batchID)).toEqual(['local-batch', 'daemon-batch'])
  })

  it('maps a daemon batch onto every field of a row, its start time in seconds', async () => {
    vi.mocked(App.GetDaemonTransferSnapshot).mockResolvedValue(wailsapp.DaemonTransferSnapshotDTO.createFrom({
      tasks: [],
      batches: [{
        batchId: 'daemon-batch', batchLabel: 'job-1', direction: 'download', sourceLabel: 'Daemon',
        total: 5, queued: 1, active: 1, completed: 2, failed: 1, cancelled: 0,
        totalBytes: 5120, progress: 0.4, speed: 100, totalKnown: true, startedAt: 1_790_000_000_500,
      }],
    }))

    await useTransferStore.getState().fetchDaemonSnapshot()

    expect(useTransferStore.getState().batches).toEqual([{
      batchID: 'daemon-batch', batchLabel: 'job-1', direction: 'download', sourceLabel: 'Daemon',
      total: 5, queued: 1, active: 1, completed: 2, failed: 1, cancelled: 0,
      totalBytes: 5120, progress: 0.4, speed: 100, totalKnown: true, startedAtUnix: 1_790_000_000,
      discoveredTotal: 5, discoveredBytes: 5120, filesPerSec: 0, etaSeconds: -1,
      skipped: 0, cancelRequested: false,
    }])
  })

  it('gives a daemon task its times as text, empty for a step not reached', async () => {
    vi.mocked(App.GetDaemonTransferSnapshot).mockResolvedValue(wailsapp.DaemonTransferSnapshotDTO.createFrom({
      tasks: [{ id: 'daemon-task', sourceLabel: 'Daemon', createdAt: 1_790_000_000_500, startedAt: 1_790_000_001_000 }],
      batches: [],
    }))

    await useTransferStore.getState().fetchDaemonSnapshot()

    expect(useTransferStore.getState().tasks[0]).toMatchObject({
      createdAt: '2026-09-21T14:13:20.500Z', startedAt: '2026-09-21T14:13:21.000Z', completedAt: '',
    })
  })

  it('a full poll tick leaves both namespaces populated', async () => {
    vi.mocked(App.GetUngroupedTransferTasks).mockResolvedValue([taskDTO({ id: 'local-task' })])
    vi.mocked(App.GetTransferBatches).mockResolvedValue([batchDTO({ batchID: 'local-batch' })])
    vi.mocked(App.GetDaemonTransferSnapshot).mockResolvedValue({
      tasks: [{ id: 'daemon-task', sourceLabel: 'Daemon', batchId: 'daemon-batch' }],
      batches: [{ batchId: 'daemon-batch', sourceLabel: 'Daemon' }],
    } as unknown as wailsapp.DaemonTransferSnapshotDTO)

    vi.useFakeTimers()
    useTransferStore.getState().startPolling(500)
    await advanceTicks(2)

    const { tasks, batches } = useTransferStore.getState()
    expect(tasks.map(t => t.id).sort()).toEqual(['daemon-task', 'local-task'])
    expect(batches.map(b => b.batchID).sort()).toEqual(['daemon-batch', 'local-batch'])
  })
})

describe('transferStore refresh of an expanded batch', () => {
  // The backend's queue: 60 failed files of batch-1, read a page at a time.
  let queue: wailsapp.TransferTaskDTO[]
  const page = (offset: number, limit: number) => queue.slice(offset, offset + limit)
  const rows = () => useTransferStore.getState().batchTasks.get('batch-1')

  beforeEach(async () => {
    queue = Array.from({ length: 60 }, (_, i) => taskDTO({ id: `t${i}`, state: 'failed', batchID: 'batch-1' }))
    vi.mocked(App.GetTransferBatches).mockResolvedValue([batchDTO({ total: 60 })])
    vi.mocked(App.GetBatchTasks).mockImplementation(async (_, offset, limit) => page(offset, limit))
    useTransferStore.getState().toggleBatchExpanded('batch-1')
    await settle()
  })

  it.each(['', 'failed'])('covers the rows Show more added, with the status filter %j', async (filter) => {
    const { setBatchStatusFilter, fetchBatchTasks, fetchBatches } = useTransferStore.getState()
    setBatchStatusFilter('batch-1', filter)
    await settle()
    await fetchBatchTasks('batch-1', BATCH_PAGE_SIZE, BATCH_PAGE_SIZE)

    queue = queue.map(t => ({ ...t, progress: 0.5 }))
    await fetchBatches()

    expect(rows()).toHaveLength(60)
    expect(rows()?.[59].progress).toBe(0.5)

    // Files that left the batch, or its filter, leave the list.
    queue = queue.slice(0, 55)
    await fetchBatches()
    expect(rows()).toHaveLength(55)
  })

  it('does not drop the rows Show more adds while it is in flight', async () => {
    const { setBatchStatusFilter, fetchBatchTasks, fetchBatches } = useTransferStore.getState()
    setBatchStatusFilter('batch-1', 'failed')
    await settle()
    let answer!: () => void
    vi.mocked(App.GetBatchTasks).mockImplementationOnce((_, offset, limit) =>
      new Promise(resolve => { answer = () => resolve(page(offset, limit)) }))

    const refresh = fetchBatches()
    await settle()
    await fetchBatchTasks('batch-1', BATCH_PAGE_SIZE, BATCH_PAGE_SIZE)
    answer()
    await refresh

    expect(rows()).toHaveLength(60)
  })
})

// The daemon's files are in its snapshot, not in the app's own queue.
describe('transferStore rows of an expanded daemon batch', () => {
  // A snapshot of one batch holding these files, by state.
  const snapshot = (...states: string[]) => {
    vi.mocked(App.GetDaemonTransferSnapshot).mockResolvedValue(wailsapp.DaemonTransferSnapshotDTO.createFrom({
      tasks: states.map((state, i) => ({ id: `d${i}`, state, name: `d${i}`, sourceLabel: 'Daemon', batchId: 'daemon-batch' })),
      batches: [{ batchId: 'daemon-batch', sourceLabel: 'Daemon', total: states.length }],
    }))
    return useTransferStore.getState().fetchDaemonSnapshot()
  }
  const rows = () => useTransferStore.getState().batchTasks.get('daemon-batch')?.map(t => `${t.id} ${t.state}`)

  it('follow each snapshot, the ones loaded with Show more too', async () => {
    await snapshot(...Array(60).fill('queued'))
    const { toggleBatchExpanded, fetchBatchTasks, fetchBatches } = useTransferStore.getState()
    toggleBatchExpanded('daemon-batch')
    await fetchBatchTasks('daemon-batch', BATCH_PAGE_SIZE, BATCH_PAGE_SIZE)

    await snapshot(...Array(60).fill('completed'))
    expect(rows()).toHaveLength(60)
    expect(rows()?.[59]).toBe('d59 completed')

    // The refresh of the app's own batches leaves them alone.
    await fetchBatches()
    expect(rows()).toHaveLength(60)
    expect(App.GetBatchTasks).not.toHaveBeenCalled()

    await snapshot('completed')
    expect(rows()).toEqual(['d0 completed'])
  })

  it('answer the status filters as the app\'s own batches do', async () => {
    await snapshot('initializing', 'active', 'queued', 'failed', 'completed')
    const { toggleBatchExpanded, setBatchStatusFilter } = useTransferStore.getState()
    toggleBatchExpanded('daemon-batch')

    setBatchStatusFilter('daemon-batch', 'inprogress')
    expect(rows()).toEqual(['d0 initializing', 'd1 active'])
    setBatchStatusFilter('daemon-batch', 'failed')
    expect(rows()).toEqual(['d3 failed'])
  })
})

// Such a file is in the rows of its batch only, not in the list of single ones.
it('a failed Retry names the file of an opened batch', async () => {
  vi.mocked(App.RetryTransfer).mockRejectedValueOnce('FAKE: refused')
  useTransferStore.setState({
    batchTasks: new Map([['batch-1', [{ ...taskDTO({ id: 't1', name: 'mesh.dat' }), speedFormatted: '', etaFormatted: '' }]]]),
  })
  await useTransferStore.getState().retryTransfer('t1')

  expect(useTransferStore.getState().actionError).toBe('Could not retry mesh.dat: FAKE: refused.')
})

describe('transferStore cancel', () => {
  // What the backend was asked to cancel, in order. Every call is recorded; the
  // ones named in refusals fail with their reason.
  let asked: string[]
  const refuse = (refusals: Record<string, string>) => {
    asked = []
    for (const name of ['CancelTransfer', 'CancelBatch', 'CancelDaemonTransfer', 'CancelDaemonBatch'] as const) {
      vi.mocked(App[name]).mockImplementation(async (id) => {
        asked.push(`${name} ${id}`)
        // A daemon that stops takes its rows with it, while Cancel All is at work.
        if (id === 'two') useTransferStore.setState({ batches: [], tasks: [] })
        if (refusals[id]) throw refusals[id]
      })
    }
  }
  const task = (id: string, overrides = {}) => ({ ...taskDTO({ id, name: `${id}.dat`, ...overrides }), speedFormatted: '', etaFormatted: '' })
  const error = () => useTransferStore.getState().actionError

  beforeEach(() => {
    useTransferStore.setState({
      batches: [
        batchDTO({ batchID: 'd-job', batchLabel: 'Auto: job', sourceLabel: 'Daemon' }),
        batchDTO({ batchID: 'own-batch', batchLabel: 'folder' }),
      ],
      tasks: [task('d-file', { sourceLabel: 'Daemon', batchID: 'd-job' }), task('one'), task('two')],
    })
  })

  it('All takes the app\'s own first, goes on after a refusal, and names what is left', async () => {
    refuse({ 'd-job': 'daemon not reachable', one: 'FAKE: refused' })
    await useTransferStore.getState().cancelAllTransfers()

    expect(asked).toEqual(['CancelBatch own-batch', 'CancelTransfer one', 'CancelTransfer two', 'CancelDaemonBatch d-job'])
    expect(error()).toBe('Could not cancel one.dat: FAKE: refused; Auto: job: daemon not reachable.')
  })

  it('All names three refusals and counts the rest', async () => {
    useTransferStore.setState({ batches: [], tasks: ['a', 'b', 'c', 'd', 'e'].map(id => task(id)) })
    refuse({ a: 'x', b: 'x', c: 'x', d: 'x', e: 'x' })
    await useTransferStore.getState().cancelAllTransfers()

    expect(error()).toBe('Could not cancel a.dat: x; b.dat: x; c.dat: x; and 2 more.')
  })

  it('of one transfer or batch says why it was refused', async () => {
    refuse({ 'd-file': 'daemon not reachable', 'own-batch': 'FAKE: refused' })
    await useTransferStore.getState().cancelTransfer('d-file')
    expect(error()).toBe('Could not cancel d-file.dat: daemon not reachable.')

    await useTransferStore.getState().cancelBatch('own-batch')
    expect(error()).toBe('Could not cancel folder: FAKE: refused.')
    expect(asked).toEqual(['CancelDaemonTransfer d-file', 'CancelBatch own-batch'])
  })

  it('reports nothing for a transfer that ended before the cancel reached it', async () => {
    refuse({ one: 'task is not cancellable', two: 'task not found' })
    await useTransferStore.getState().cancelTransfer('one')
    expect(error()).toBeNull()
    await useTransferStore.getState().cancelTransfer('two')
    expect(error()).toBeNull()
  })
})

describe('byLatestEnd', () => {
  const ended = (id: string, completedAt?: unknown) => ({ id, completedAt }) as TransferTask

  it('orders by the moment, whatever the UTC offset, unfinished last', () => {
    const tasks = [ended('none'), ended('daemon', '2026-12-23T01:00:00.000Z'), ended('gui', '2026-12-22T18:00:00-08:00')]
    expect(tasks.sort(byLatestEnd).map(t => t.id)).toEqual(['gui', 'daemon', 'none'])
  })

  it('takes a value of the wrong type without throwing', () => {
    const tasks = [ended('object', {}), ended('text', 'soon'), ended('number', 1_790_000_000_000)]
    expect(tasks.sort(byLatestEnd)[0].id).toBe('number')
  })
})

describe('classifyError', () => {
  it('classifies quota exhaustion under both spellings', () => {
    // Linux
    expect(classifyError('write /vol/f: disk quota exceeded')).toBe('disk_space')
    // macOS strerror(EDQUOT)
    expect(classifyError('write /vol/f: disc quota exceeded')).toBe('disk_space')
  })

  it('leaves unrelated failures generic', () => {
    expect(classifyError('connection reset by peer')).toBe('generic')
    expect(classifyError(undefined)).toBe('generic')
  })
})

describe('transferStore enumeration reconciliation', () => {
  it('reaps a stale finished enumeration but keeps one that failed', async () => {
    const longAgo = Date.now() - 60000
    useTransferStore.setState({
      enumerations: [
        enumeration({ id: 'ok', completedAt: longAgo, lastEventAt: longAgo }),
        enumeration({ id: 'boom', completedAt: longAgo, lastEventAt: longAgo, error: 'permission denied' }),
      ],
    })

    await useTransferStore.getState().fetchBatches(false)

    expect(useTransferStore.getState().enumerations.map(e => e.id)).toEqual(['boom'])
  })

  it('Clear Completed drops finished enumerations, including failed ones', async () => {
    const longAgo = Date.now() - 60000
    useTransferStore.setState({
      enumerations: [
        enumeration({ id: 'boom', completedAt: longAgo, lastEventAt: longAgo, error: 'permission denied' }),
        enumeration({ id: 'scanning', isComplete: false, completedAt: undefined }),
      ],
    })

    await useTransferStore.getState().clearCompletedTransfers()

    expect(App.ClearCompletedTransfers).toHaveBeenCalled()
    expect(useTransferStore.getState().enumerations.map(e => e.id)).toEqual(['scanning'])
  })

  it('Clear Completed refetches only once the backend has cleared', async () => {
    let cleared!: () => void
    vi.mocked(App.ClearCompletedTransfers).mockReturnValueOnce(new Promise<void>((r) => { cleared = r }))

    const clearing = useTransferStore.getState().clearCompletedTransfers()
    await settle()
    expect(App.GetTransferBatches).not.toHaveBeenCalled()

    cleared()
    await clearing
    expect(App.GetTransferBatches).toHaveBeenCalled()
  })

  it('Clear Completed that the backend refuses keeps the rows and rejects nothing', async () => {
    useTransferStore.setState({ enumerations: [enumeration({ id: 'boom', error: 'permission denied' })] })
    vi.mocked(App.ClearCompletedTransfers).mockRejectedValueOnce(new Error('FAKE clear refused'))

    await useTransferStore.getState().clearCompletedTransfers()

    expect(useTransferStore.getState().enumerations.map(e => e.id)).toEqual(['boom'])
  })
})
