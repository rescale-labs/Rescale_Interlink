import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { TransfersTab } from './TransfersTab'
import { wailsapp } from '../../../wailsjs/go/models'
import { useTransferStore } from '../../stores'

vi.mock('../../App', () => ({
  useTabNavigation: () => ({ activeTabName: 'Transfers', switchToTab: vi.fn() }),
}))

// What the tab polls. Only the daemon has transfers in these tests.
const app = vi.hoisted(() => ({
  GetTransferBatches: vi.fn(() => Promise.resolve([])),
  GetUngroupedTransferTasks: vi.fn(() => Promise.resolve([])),
  GetTransferStats: vi.fn(() => Promise.resolve({
    queued: 0, initializing: 0, active: 0, paused: 0, completed: 0, failed: 0, cancelled: 0, total: 0,
  })),
  GetDaemonTransferSnapshot: vi.fn(),
}))
vi.mock('../../../wailsjs/go/wailsapp/App', () => app)

// A finished auto-download of five files, with every field the daemon sends.
const daemonBatch = (overrides: Partial<wailsapp.DaemonBatchStatsDTO> = {}): wailsapp.DaemonBatchStatsDTO => ({
  batchId: 'daemon-batch', batchLabel: 'job-1', direction: 'download', sourceLabel: 'Daemon',
  total: 5, queued: 0, active: 0, completed: 5, failed: 0, cancelled: 0,
  totalBytes: 5120, progress: 1, speed: 0, totalKnown: true, ...overrides,
})

const showDaemon = (snapshot: Partial<wailsapp.DaemonTransferSnapshotDTO>) => {
  app.GetDaemonTransferSnapshot.mockResolvedValue({ tasks: [], batches: [], ...snapshot })
  render(<TransfersTab />)
}

beforeEach(() => {
  vi.clearAllMocks()
  useTransferStore.setState({ tasks: [], batches: [] })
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
})
