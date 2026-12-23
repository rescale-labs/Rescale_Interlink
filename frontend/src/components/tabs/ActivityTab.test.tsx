import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { ActivityTab } from './ActivityTab'
import { useRunStore } from '../../stores'

vi.mock('../../App', () => ({
  useTabNavigation: () => ({ activeTabName: 'Activity Logs', switchToTab: vi.fn() }),
}))

const app = vi.hoisted(() => ({
  GetDaemonStatus: vi.fn(() => Promise.resolve({ running: false, ipcConnected: false })),
  GetRunHistory: vi.fn(() => Promise.resolve([
    { runId: 'run_7', runType: 'pur', modTime: '2026-12-01T10:00:00Z', jobCount: 0 },
  ])),
  GetHistoricalJobRows: vi.fn(),
}))
vi.mock('../../../wailsjs/go/wailsapp/App', () => app)

afterEach(() => {
  cleanup()
  useRunStore.setState({ completedRuns: [] })
})

// The backend refuses a state file it cannot read, one cut short for example.
it('says why a run from disk cannot be shown, and tries again when asked or reopened', async () => {
  const refusal = 'failed to read run run_7: FAKE: wrong number of fields'
  app.GetHistoricalJobRows.mockRejectedValueOnce(refusal).mockRejectedValueOnce(refusal)
    .mockResolvedValue([{ index: 0, jobName: 'job_1', directory: '/scratch/job_1' }])
  useRunStore.setState({
    completedRuns: [{
      runId: 'run_8', runType: 'pur', startTime: 0, totalJobs: 1, completedJobs: 1, failedJobs: 0,
      unconfirmedJobs: 0, durationMs: 1000, jobRows: [], finalStatus: 'completed',
    }],
  })

  render(<ActivityTab />)
  fireEvent.click(screen.getByRole('button', { name: /Run History/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Load from disk' }))
  const run = await screen.findByRole('button', { name: /^disk/ })

  fireEvent.click(run)
  expect(screen.getByText('Loading job rows...')).toBeInTheDocument()
  expect(await screen.findByText(refusal)).toBeInTheDocument()
  expect(screen.queryByText('Loading job rows...')).toBeNull()

  fireEvent.click(run)
  expect(screen.queryByText(refusal)).toBeNull()
  fireEvent.click(run)
  expect(screen.getByText('Loading job rows...')).toBeInTheDocument()
  expect(await screen.findByText(refusal)).toBeInTheDocument()
  expect(app.GetHistoricalJobRows).toHaveBeenCalledTimes(2)

  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByText('job_1')).toBeInTheDocument()
  expect(screen.queryByText(refusal)).toBeNull()
})
