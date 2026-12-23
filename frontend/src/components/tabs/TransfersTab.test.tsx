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
  GetTransferBatches: vi.fn(),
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
  app.GetTransferBatches.mockResolvedValue([])
  app.GetUngroupedTransferTasks.mockResolvedValue([])
  useTransferStore.setState({
    tasks: [], batches: [], expandedBatches: new Set(), batchTasks: new Map(), batchStatusFilter: new Map(),
    actionError: null, folderCheckStatus: null, enumerations: [],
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
    expect(screen.queryByTitle('file-0.dat')).toBeNull()

    fireEvent.click(batchRow)
    expect(screen.getAllByTitle(/^file-\d+\.dat$/)).toHaveLength(50)
    fireEvent.click(screen.getByRole('button', { name: 'Show more (10 remaining)' }))
    expect(screen.getAllByTitle(/^file-\d+\.dat$/)).toHaveLength(60)
    expect(screen.queryByRole('button', { name: /Show more/ })).toBeNull()
  })
})

// The browser cuts what does not fit from the first part of a name; the second
// part, its last ten characters, does not shrink.
describe('TransfersTab names', () => {
  const alwaysShown = async (title: string) => {
    const end = (await screen.findByTitle(title)).lastElementChild!
    expect(end).toHaveClass('flex-shrink-0')
    return end.textContent
  }

  it('keep their end in every kind of row, which tells two of one name apart', async () => {
    act(() => useTransferStore.setState({
      folderCheckStatus: { folderName: 'wing-section-optimization_v2', message: 'Checking destination' },
      enumerations: [{
        id: 'e', folderName: 'wing-section-optimization_AbCdEf', direction: 'download', foldersFound: 0, filesFound: 0,
        bytesFound: 0, isComplete: false, lastEventAt: Date.now(),
      }],
    }))
    app.GetTransferBatches.mockResolvedValue([{
      ...daemonBatch(), batchID: 'b', batchLabel: 'wing-section-optimization_GhIjKl', sourceLabel: 'FileBrowser',
    }])
    app.GetUngroupedTransferTasks.mockResolvedValue([
      { ...failedTask('t', 0), name: 'process_output_from_a_run_AbCdEf.log', sourceLabel: 'FileBrowser' },
    ])
    showDaemon({})

    expect(await alwaysShown('wing-section-optimization_v2')).toBe('ization_v2')
    expect(await alwaysShown('wing-section-optimization_AbCdEf')).toBe('ion_AbCdEf')
    expect(await alwaysShown('wing-section-optimization_GhIjKl')).toBe('ion_GhIjKl')
    expect(await alwaysShown('process_output_from_a_run_AbCdEf.log')).toBe('AbCdEf.log')
  })

  // Few characters, and wider than the column.
  it.each([
    'WINGTIP_RUN_AbCdEf', 'MOTOR_HOUSING_ABCD', 'MOTOR_RUN_ABCDEF', '20260101_00000000',
  ])('keep their end in wide letters too: %s', async (name) => {
    showDaemon({ batches: [daemonBatch({ batchLabel: name })] })
    expect(await alwaysShown(name)).toBe(name.slice(-10))
  })

  it('are the job\'s in an auto-download row, with the attempt on the line below', async () => {
    showDaemon({ batches: ['Auto: wing-section-optimization (attempt 2)', 'Auto: wingtip-vortex-study-b'].map(
      batchLabel => daemonBatch({ batchId: batchLabel, batchLabel })) })

    expect(await alwaysShown('Auto: wing-section-optimization (attempt 2)')).toBe('timization')
    expect(screen.getByTitle('Auto: wing-section-optimization (attempt 2)')).toHaveTextContent(/^wing-section-optimization$/)
    expect(screen.getByTitle('Auto: wingtip-vortex-study-b')).toHaveTextContent(/^wingtip-vortex-study-b$/)
    expect(screen.getAllByText(/Attempt 2: Completed 5 of 5 files/)).toHaveLength(1)
  })

  // Cut in two, letters written from right to left would change places.
  it.each([
    ['short', 'results_2026.dat'],
    ['short, in wide letters', '解析ケース.dat'],
    ['in Arabic', 'نتائج محاكاة الهواء حول الجناح_AbCdEf'],
    ['in Hebrew', 'תוצאות סימולציה של כנף המטוס_AbCdEf'],
  ])('are one text when %s', async (_, name) => {
    showDaemon({ batches: [daemonBatch({ batchLabel: name })] })
    expect((await screen.findByTitle(name)).children).toHaveLength(0)
  })

  it.each([
    ['whole, after a triple click', () => {}, 'wing-section-optimization_AbCdEf'],
    ['whole, with what follows it', (range: Range) => range.setEndAfter(screen.getByText(/Completed 5 of 5 files —/)), 'wing-section-optimization_AbCdEf\nDaemon'],
  ])('are copied %s, as one line', async (_, extend, copied) => {
    const name = 'wing-section-optimization_AbCdEf'
    showDaemon({ batches: [daemonBatch({ batchLabel: name })] })
    const row = await screen.findByTitle(name)
    fireEvent.click(row, { detail: 3 })
    const selection = window.getSelection()!
    expect(String(selection)).toBe(name)

    // A browser ends a line after each part, jsdom does not.
    extend(selection.getRangeAt(0))
    vi.spyOn(selection, 'toString').mockReturnValueOnce(`${copied.replace('ion_', '\nion_')}\n`)
    const setData = vi.fn()
    fireEvent.copy(row, { clipboardData: { setData } })
    expect(setData).toHaveBeenCalledWith('text/plain', copied)
  })

  it('are cut between whole characters', async () => {
    const korean = '사례연구_이월분석결과_AbCd'.normalize('NFD')
    const emoji = 'case_of_\u{1F600}_12345678'
    showDaemon({ batches: [korean, emoji].map(batchLabel => daemonBatch({ batchId: batchLabel, batchLabel })) })

    expect(await alwaysShown(korean)).toBe('월분석결과_AbCd')
    expect(await alwaysShown(emoji)).toBe('\u{1F600}_12345678')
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
      'Could not retry a.dat: daemon not reachable. If auto-download is not running, start it in the Setup tab: it tries unfinished jobs again by itself.' +
      ' After 5 failed attempts it holds a job until you run: rescale-int daemon retry --all',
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
