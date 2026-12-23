import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { TransfersTab } from './TransfersTab'
import { wailsapp } from '../../../wailsjs/go/models'
import { useTransferStore } from '../../stores'

vi.mock('../../App', () => ({
  useTabNavigation: () => ({ activeTabName: 'Transfers', switchToTab: vi.fn() }),
}))

// What the tab polls. Only the daemon has transfers in these tests.
const app = vi.hoisted(() => ({
  GetTransferBatches: vi.fn(() => Promise.resolve([])),
  GetUngroupedTransferTasks: vi.fn(),
  GetTransferStats: vi.fn(),
  GetDaemonTransferSnapshot: vi.fn(),
  // The app's own queue has none of the daemon's files.
  GetBatchTasks: vi.fn(() => Promise.resolve([])),
  RetryFailedInDaemonBatch: vi.fn(() => Promise.resolve()),
  RetryTransfer: vi.fn(() => Promise.resolve('')),
}))
vi.mock('../../../wailsjs/go/wailsapp/App', () => app)

// A finished auto-download of five files, with every field the daemon sends.
const daemonBatch = (overrides: Partial<wailsapp.DaemonBatchStatsDTO> = {}): wailsapp.DaemonBatchStatsDTO => ({
  batchId: 'daemon-batch', batchLabel: 'job-1', direction: 'download', sourceLabel: 'Daemon',
  total: 5, queued: 0, active: 0, completed: 5, failed: 0, cancelled: 0,
  totalBytes: 5120, progress: 1, speed: 0, totalKnown: true, ...overrides,
})

// An auto-download that ran out of disk space.
const failedTask = (id: string, completedAt: number): wailsapp.DaemonTransferTaskDTO => ({
  id, type: 'download', state: 'failed', name: `${id}.dat`, source: id, dest: `/downloads/${id}.dat`,
  size: 1024, progress: 0, speed: 0, error: 'insufficient disk space: have 1.0 GB available, need 2.0 GB',
  sourceLabel: 'Daemon', batchId: 'daemon-batch', batchLabel: 'job-1',
  createdAt: 1_790_000_000_000, startedAt: 1_790_000_001_000, completedAt,
})

const showDaemon = (snapshot: Partial<wailsapp.DaemonTransferSnapshotDTO>) => {
  app.GetDaemonTransferSnapshot.mockResolvedValue({ tasks: [], batches: [], ...snapshot })
  render(<TransfersTab />)
}

beforeEach(() => {
  vi.clearAllMocks()
  app.GetTransferStats.mockResolvedValue({
    queued: 0, initializing: 0, active: 0, paused: 0, completed: 0, failed: 0, cancelled: 0, total: 0,
  })
  app.GetUngroupedTransferTasks.mockResolvedValue([])
  useTransferStore.setState({
    tasks: [], batches: [], expandedBatches: new Set(), batchTasks: new Map(), batchStatusFilter: new Map(),
    retryError: null,
  })
})

afterEach(() => {
  cleanup()
})

describe('TransfersTab auto-download batches', () => {
  it('counts a finished job\'s files and calls it complete', async () => {
    showDaemon({ batches: [daemonBatch()] })

    expect(await screen.findByText('100% — Completed 5 of 5 files')).toBeInTheDocument()
    expect(screen.getByText('Complete')).toBeInTheDocument()
    expect(screen.queryByText(/NaN/)).toBeNull()
  })

  it('does not call a finished one-file job empty', async () => {
    showDaemon({ batches: [daemonBatch({ total: 1, completed: 1 })] })

    expect(await screen.findByText('100% — Completed 1 of 1 files')).toBeInTheDocument()
    expect(screen.queryByText(/No files to download/)).toBeNull()
  })

  it('lists its files, each once and only while expanded, a page at a time', async () => {
    const done = (i: number) => ({ ...failedTask(`file-${i}`, 1_790_000_002_000), state: 'completed', error: '' })
    showDaemon({
      batches: [daemonBatch({ total: 60, completed: 60 })],
      tasks: Array.from({ length: 60 }, (_, i) => done(i)),
    })

    const batchRow = await screen.findByText('job-1')
    expect(screen.queryByText('file-0.dat')).toBeNull()

    fireEvent.click(batchRow)
    expect(screen.getAllByText(/^file-\d+\.dat$/)).toHaveLength(50)
    fireEvent.click(screen.getByRole('button', { name: 'Show more (10 remaining)' }))
    expect(screen.getAllByText(/^file-\d+\.dat$/)).toHaveLength(60)
    expect(screen.queryByRole('button', { name: /Show more/ })).toBeNull()
  })
})

describe('TransfersTab batch names', () => {
  it('show the end of a long name, which tells two folders with the same name apart', async () => {
    showDaemon({ batches: ['AbCdEf', 'GhIjKl'].map(id =>
      daemonBatch({ batchId: id, batchLabel: `wing-section-optimization_${id}` })) })

    expect(await screen.findByText('wing-secti...on_AbCdEf')).toBeInTheDocument()
    expect(screen.getByText('wing-secti...on_GhIjKl')).toBeInTheDocument()
  })
})

describe('TransfersTab counts', () => {
  const states = ['queued', 'active', 'completed', 'completed', 'failed']
  const snapshot = {
    batches: [daemonBatch({ queued: 1, active: 1, completed: 2, failed: 1 })],
    tasks: states.map((state, i) => ({ ...failedTask(`file-${i}`, 0), state, error: '' })),
  }

  it('count the auto-downloads listed, and offer no Clear Completed for them', async () => {
    showDaemon(snapshot)

    expect(await screen.findByText('5 transfers')).toBeInTheDocument()
    expect(screen.getByText('(2 active)')).toBeInTheDocument()
    expect(screen.getByText('in 1 batch')).toBeInTheDocument()
    expect(screen.getByText('2 completed')).toBeInTheDocument()
    // That button clears the app's own list, which is empty here.
    expect(screen.queryByRole('button', { name: 'Clear Completed' })).toBeNull()
  })

  it('add them to the app\'s own transfers', async () => {
    app.GetTransferStats.mockResolvedValue({
      queued: 0, initializing: 0, active: 1, paused: 0, completed: 3, failed: 0, cancelled: 0, total: 4,
    })
    showDaemon(snapshot)

    expect(await screen.findByText('9 transfers')).toBeInTheDocument()
    expect(screen.getByText('(3 active)')).toBeInTheDocument()
    expect(screen.getByText('5 completed')).toBeInTheDocument()
  })
})

describe('TransfersTab auto-download failures', () => {
  it('shows the disk space banner when two files failed for lack of space', async () => {
    showDaemon({ tasks: [failedTask('a', 1_790_000_002_000), failedTask('b', 1_790_000_003_000)] })

    expect(await screen.findByText('2 downloads failed: insufficient disk space.')).toBeInTheDocument()
    expect(screen.getAllByText('No disk space')).toHaveLength(2)
  })

  it('retries a failed file through the daemon, and says what else that retries', async () => {
    showDaemon({ tasks: [failedTask('a', 1_790_000_002_000)] })

    const retry = await screen.findByRole('button', { name: 'Retry' })
    expect(retry).toHaveAttribute('title', 'Retries every failed file of this job')
    fireEvent.click(retry)

    expect(app.RetryFailedInDaemonBatch).toHaveBeenCalledWith('daemon-batch')
    expect(app.RetryTransfer).not.toHaveBeenCalled()
  })

  // A daemon that stopped answering has no rows either, so the reason outlives them.
  it('says why a Retry did nothing, on a file and on its batch, until the next one works', async () => {
    showDaemon({ batches: [daemonBatch({ completed: 4, failed: 1 })], tasks: [failedTask('a', 1_790_000_002_000)] })
    const batchRow = await screen.findByText('job-1')
    const retryButtons = () => screen.getAllByRole('button', { name: 'Retry' })
    app.RetryFailedInDaemonBatch.mockRejectedValueOnce('daemon not reachable').mockRejectedValueOnce('FAKE: timed out')

    fireEvent.click(batchRow)
    fireEvent.click(retryButtons()[1]) // the file's
    expect(await screen.findByText(
      'Could not retry a.dat: daemon not reachable. If auto-download is not running, start it in the Setup tab: it tries unfinished jobs again by itself.',
    )).toBeInTheDocument()
    act(() => useTransferStore.setState({ batches: [], tasks: [] }))
    expect(screen.getByText(/^Could not retry a\.dat/)).toBeInTheDocument()

    fireEvent.click((await screen.findAllByRole('button', { name: 'Retry' }))[0]) // the batch's
    expect(await screen.findByText(/^Could not retry the failed files of job-1: FAKE: timed out\./)).toBeInTheDocument()
    fireEvent.click(retryButtons()[0])
    await waitFor(() => expect(screen.queryByText(/^Could not retry/)).toBeNull())
  })

  it('says why a Retry of the app\'s own transfer did nothing, until dismissed', async () => {
    const own = { ...failedTask('own', 0), error: 'FAKE: 500', sourceLabel: 'FileBrowser', batchID: '' }
    app.GetUngroupedTransferTasks.mockResolvedValue([own])
    app.RetryTransfer.mockRejectedValueOnce(new Error('FAKE: task not found'))
    showDaemon({})

    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Could not retry own.dat: FAKE: task not found.')).toBeInTheDocument()
    fireEvent.click(screen.getByTitle('Dismiss'))
    expect(screen.queryByText(/^Could not retry/)).toBeNull()
  })

  // The daemon's retry leaves cancelled files alone, so the button would do nothing.
  it('offers no Retry on a cancelled file', async () => {
    showDaemon({ tasks: [{ ...failedTask('a', 1_790_000_002_000), state: 'cancelled', error: '' }] })

    expect(await screen.findByText('Cancelled')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })
})
