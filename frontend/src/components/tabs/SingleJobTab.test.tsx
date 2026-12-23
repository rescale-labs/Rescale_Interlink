import { describe, it, expect, afterEach, vi } from 'vitest'
import { act, render, screen, fireEvent, cleanup } from '@testing-library/react'
import { SingleJobTab } from './SingleJobTab'
import { useConfigStore, useRunStore } from '../../stores'
import { useSingleJobStore } from '../../stores/singleJobStore'
import type { JobRow } from '../../types/jobs'
import type { QueuedJob, RunState } from '../../types/run'
import { computeStageStats } from '../../utils/stageStats'
import * as App from '../../../wailsjs/go/wailsapp/App'
import { wailsapp } from '../../../wailsjs/go/models'

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  useRunStore.getState().stopPolling()
  useRunStore.setState({ activeRun: null, completedRuns: [], purViewMode: 'auto', queuedJob: null, queueStatus: null })
  useSingleJobStore.getState().reset()
})

const row = (overrides: Partial<JobRow> = {}): JobRow => ({
  index: 0,
  directory: '/scratch/Sim_A',
  jobName: 'Sim_A',
  tarStatus: 'completed',
  uploadStatus: 'completed',
  uploadProgress: 100,
  createStatus: 'completed',
  submitStatus: 'completed',
  status: 'completed',
  jobId: 'job-123',
  error: '',
  ...overrides,
})

// A single job run left in a terminal state, as the store finalizes it.
function singleRun(status: RunState, jobRows: JobRow[]) {
  useSingleJobStore.setState({ state: 'executing', runId: 'run_1' })
  useRunStore.setState({
    activeRun: {
      runId: 'run_1',
      runType: 'single',
      startTime: Date.now(),
      status,
      totalJobs: 1,
      completedJobs: status === 'completed' ? 1 : 0,
      failedJobs: 0,
      unconfirmedJobs: status === 'unconfirmed' ? 1 : 0,
      durationMs: 1000,
      jobRows,
      pipelineStageStats: computeStageStats(jobRows),
      pipelineLogs: [],
    },
  })
}

const unconfirmedRow = row({
  createStatus: 'indeterminate',
  submitStatus: 'indeterminate',
  status: 'indeterminate',
  jobId: '',
  error: 'job may exist: the answer to the create request was lost',
})

describe('SingleJobTab with an unconfirmed creation', () => {
  it('stops waiting and names the job whose creation was never confirmed', () => {
    singleRun('unconfirmed', [unconfirmedRow])

    render(<SingleJobTab />)

    expect(screen.getByText(/Sim_A could not be confirmed as created/)).toBeInTheDocument()
    expect(screen.getByText(/[Cc]heck the platform/)).toBeInTheDocument()
    expect(screen.queryByText(/Please wait/)).toBeNull()
    expect(screen.queryByText('Job Submitted Successfully!')).toBeNull()
  })

  it('offers Submit Another Job and clears the run when it is taken', async () => {
    singleRun('unconfirmed', [unconfirmedRow])

    render(<SingleJobTab />)
    fireEvent.click(screen.getByRole('button', { name: /submit another job/i }))

    await vi.waitFor(() => expect(useSingleJobStore.getState().state).toBe('initial'))
    expect(useRunStore.getState().activeRun).toBeNull()
  })

  it('takes the workflow to its final step and offers no cancellation', () => {
    singleRun('unconfirmed', [unconfirmedRow])

    render(<SingleJobTab />)

    // The run is over: the step indicator is on 'Complete' and the view that
    // reports the ambiguity is a terminal one.
    expect(useSingleJobStore.getState().state).toBe('completed')
    expect(screen.queryByRole('button', { name: /^cancel$/i })).toBeNull()
    expect(screen.getByRole('button', { name: /submit another job/i })).toBeInTheDocument()
  })

  it('sends a cancelled run to the failure view, not the unconfirmed one', () => {
    singleRun('cancelled', [row({ submitStatus: 'cancelled', status: 'cancelled', jobId: '' })])

    render(<SingleJobTab />)

    expect(useSingleJobStore.getState().state).toBe('failed')
    expect(screen.getByText('Job Submission Failed')).toBeInTheDocument()
    expect(screen.queryByText(/could not be confirmed as created/)).toBeNull()
  })

  // Try Again is one step from creating it a second time, also when the next
  // submit is refused.
  it.each([
    ['cancelled', 'may exist', { jobId: '' }, 1, 'Sim_A could not be confirmed as created', 'Job cancelled by user'],
    ['cancelled', 'exists', {}, 0, 'Sim_A was created, with the job ID job-123', 'Job cancelled by user'],
    ['failed', 'exists', { submitStatus: 'failed', error: 'FAKE: submit refused' }, 0, 'Sim_A was created, with the job ID job-123', 'FAKE: submit refused'],
  ] as const)('says so when a %s job %s, also on the review step', async (status, _, overrides, unconfirmedJobs, text, reason) => {
    singleRun(status, [row({ createStatus: 'creating', submitStatus: 'creating', ...overrides })])
    useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, unconfirmedJobs } }))
    useSingleJobStore.setState({ directory: '/scratch/Sim_A' })

    render(<SingleJobTab />)

    expect(screen.getByText(reason)).toBeInTheDocument()
    expect(screen.getByText(text)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Try Again' }))
    expect(screen.getByText(text)).toBeInTheDocument()

    vi.mocked(App.StartSingleJob).mockRejectedValueOnce('FAKE: refused')
    fireEvent.click(screen.getByRole('button', { name: 'Submit Job' }))
    expect(await screen.findByText('The job was not started: FAKE: refused')).toBeInTheDocument()
    expect(screen.getByText(text)).toBeInTheDocument()
  })

  it('sends a failed run to the failure view', () => {
    singleRun('failed', [row({ submitStatus: 'failed', status: 'failed', jobId: '', error: 'create rejected' })])

    render(<SingleJobTab />)

    expect(useSingleJobStore.getState().state).toBe('failed')
    expect(screen.getByText('Job Submission Failed')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /try again/i })).toBeInTheDocument()
    expect(screen.queryByText(/could not be confirmed as created/)).toBeNull()
  })

  it('says that a run ended without a result, and does not call it submitted', () => {
    singleRun('interrupted', [row({ submitStatus: 'pending', status: 'pending', jobId: '' })])

    render(<SingleJobTab />)

    expect(screen.getByText('Job Ended without a Result')).toBeInTheDocument()
    expect(screen.getByText(/^The run ended without reporting a result\. Check Activity Logs/)).toBeInTheDocument()
  })

  it('leaves an ordinary completed single job alone', () => {
    singleRun('completed', [row()])

    render(<SingleJobTab />)

    expect(screen.getByText('Job Submitted Successfully!')).toBeInTheDocument()
    expect(screen.queryByText(/could not be confirmed as created/)).toBeNull()
  })

  it('does not call a job submitted that was only to be created', () => {
    singleRun('completed', [row({ submitStatus: 'pending' })]) // until the run's last rows are read
    const { unmount } = render(<SingleJobTab />)
    expect(screen.getByText('Job Complete')).toBeInTheDocument()
    unmount()

    singleRun('completed', [row({ submitStatus: 'skipped' })])
    render(<SingleJobTab />)

    expect(screen.getByText('Job Created, Not Submitted')).toBeInTheDocument()
    expect(screen.getByText('job-123')).toBeInTheDocument()
    expect(screen.queryByText('Job Submitted Successfully!')).toBeNull()
  })

  it('still waits while the run is active', () => {
    singleRun('active', [row({ submitStatus: 'pending', status: 'running', jobId: '' })])

    render(<SingleJobTab />)

    expect(screen.getByText(/Please wait/)).toBeInTheDocument()
    expect(screen.queryByText(/could not be confirmed as created/)).toBeNull()
  })
})

// A jobs list loads its first job as the template, from JSON as from CSV, as
// PUR does, and says so when the list had others. A file that cannot be loaded
// says why, whatever its format.
describe('SingleJobTab loading job settings from a file', () => {
  it.each([
    ['JSON File', 'LoadJobsFromJSON', ['Sim_A', 'Sim_B'], 'Loaded the first of 2 jobs as the template.'],
    ['JSON File', 'LoadJobsFromJSON', ['Sim_A'], null],
    ['CSV File', 'LoadJobsFromCSV', ['Sim_A', 'Sim_B'], 'Loaded the first of 2 jobs as the template.'],
  ] as const)('takes the first job from a %s (%s of %j)', async (button, loader, names, notice) => {
    vi.mocked(App.SelectFile).mockResolvedValueOnce('/fake/jobs')
    vi.mocked(App[loader]).mockResolvedValueOnce(names.map((jobName) => ({ jobName })) as wailsapp.JobSpecDTO[])

    render(<SingleJobTab />)
    fireEvent.click(screen.getByRole('button', { name: /Load Existing Job Settings/ }))
    fireEvent.click(screen.getByRole('button', { name: button }))

    await vi.waitFor(() => expect(useSingleJobStore.getState().job?.jobName).toBe('Sim_A'))
    expect(useSingleJobStore.getState().state).toBe('jobConfigured')
    expect(screen.queryByText(/Loaded the first of/)?.textContent ?? null).toBe(notice)
  })

  it('says why an SGE script could not be loaded', async () => {
    vi.mocked(App.SelectFile).mockResolvedValueOnce('/fake/job.sh')
    vi.mocked(App.LoadJobFromSGE).mockRejectedValueOnce(new Error('FAKE: not an SGE script'))

    render(<SingleJobTab />)
    fireEvent.click(screen.getByRole('button', { name: /Load Existing Job Settings/ }))
    fireEvent.click(screen.getByRole('button', { name: 'SGE Script' }))

    expect(await screen.findByText('FAKE: not an SGE script')).toBeInTheDocument()
  })
})

it('SingleJobTab stays on the review step with its job when the backend refuses a start, and says why', async () => {
  vi.mocked(App.StartSingleJob).mockRejectedValueOnce('FAKE: the new connection settings are not in use yet')
  useSingleJobStore.setState({ state: 'inputsReady', directory: '/scratch/Sim_A' })

  render(<SingleJobTab />)
  fireEvent.click(screen.getByRole('button', { name: 'Submit Job' }))

  expect(await screen.findByText('The job was not started: FAKE: the new connection settings are not in use yet')).toBeInTheDocument()
  expect(screen.getByText('/scratch/Sim_A')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Submit Job' })).toBeInTheDocument()
})

describe('SingleJobTab after a submit', () => {
  const submit = () => {
    useSingleJobStore.setState({ state: 'inputsReady', directory: '/scratch/Sim_B' })
    render(<SingleJobTab />)
    fireEvent.click(screen.getByRole('button', { name: 'Submit Job' }))
  }
  const registered = () => vi.waitFor(() => expect(useRunStore.getState().activeRun?.runId).toBe('single_2'))
  const setStatus = (status: RunState) =>
    act(() => useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, status } })))

  // The earlier one was started by the queue, which leaves the tab on its step.
  it.each(['single', 'pur'] as const)('shows that run, not a %s run that is over', async (runType) => {
    let started!: (runId: string) => void
    vi.mocked(App.StartSingleJob).mockReturnValueOnce(new Promise((resolve) => { started = resolve }))
    singleRun('completed', [row()])
    useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, runType } }))
    submit()
    expect(await screen.findByText('Submitting Job...')).toBeInTheDocument()

    started('single_2')
    await registered()
    expect(screen.getByText('Submitting Job...')).toBeInTheDocument()
    setStatus('failed')
    expect(screen.getByText('Job Submission Failed')).toBeInTheDocument()
  })

  it('says why its job failed, also once a queued run has begun, and goes back to it with Try Again', async () => {
    submit()
    await vi.waitFor(() => expect(useRunStore.getState().activeRun?.runId).toBe('single_1'))
    act(() => useRunStore.setState((s) => ({
      activeRun: { ...s.activeRun!, runId: 'run_3', runType: 'pur' },
      completedRuns: [{
        ...s.activeRun!, finalStatus: 'failed', jobRows: [row({ submitStatus: 'failed', jobId: '', error: 'FAKE: create rejected' })],
      }],
    })))
    expect(screen.getByText('Job Submission Failed')).toBeInTheDocument()
    expect(screen.getByText('FAKE: create rejected')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Try Again' }))
    expect(screen.getByText('Review and Submit')).toBeInTheDocument()
    expect(screen.getByText('/scratch/Sim_B')).toBeInTheDocument()
  })

  // Cancel waits five seconds for the backend's completion event.
  it('says that its job was cancelled, and stays on the review step after Try Again', async () => {
    vi.useFakeTimers()
    try {
      singleRun('active', [row({ submitStatus: 'pending', jobId: '' })])
      render(<SingleJobTab />)
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
      expect(screen.getByText('Job cancelled by user')).toBeInTheDocument()
      expect(screen.getByText(/^The cancelled run is still stopping: /)).toBeInTheDocument()

      fireEvent.click(screen.getByRole('button', { name: 'Try Again' }))
      await act(() => vi.advanceTimersByTimeAsync(6000))
      expect(screen.getByText('Review and Submit')).toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })
})

it('SingleJobTab names a queued job that was refused, on any step', () => {
  useRunStore.setState({
    queueStatus: 'failed: FAKE: refused',
    queuedJob: { runType: 'single', input: { job: { jobName: 'Sim_A' } } } as QueuedJob,
  })
  render(<SingleJobTab />)

  expect(screen.getByText('Queue failed: FAKE: refused')).toBeInTheDocument()
  expect(screen.getByText('The queued job "Sim_A" is kept.')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Start Again' })).toBeInTheDocument()
})

// Queueing the job here would drop the run that waits or is kept.
it.each([
  ['queued', 'Run Queued'],
  ['failed: FAKE: refused', 'Queue Job'],
])('SingleJobTab queues no second run while one is %s', (queueStatus, label) => {
  const queuedJob = { runType: 'pur', input: { jobs: [{ jobName: 'Run_1' }, { jobName: 'Run_2' }] } } as QueuedJob
  singleRun('active', [row()])
  useRunStore.setState({ queueStatus, queuedJob })
  useSingleJobStore.setState({ state: 'inputsReady', directory: '/scratch/Sim_B' })

  render(<SingleJobTab />)
  const button = screen.getByRole('button', { name: label })
  expect(button).toBeDisabled()
  expect(button).toHaveAttribute('title', 'One run can be queued at a time')
})

describe('SingleJobTab starting a job whose settings were refused', () => {
  it('stays on the review step and shows why nothing started, until the step is left', async () => {
    let refuse!: (err: Error) => void
    vi.mocked(App.UpdateConfig).mockReturnValueOnce(new Promise((_, reject) => { refuse = reject }))
    useConfigStore.setState({ config: new wailsapp.ConfigDTO({}) })
    useSingleJobStore.setState({ state: 'jobConfigured', directory: '/scratch/Sim_A' })

    render(<SingleJobTab />)
    const exclude = screen.getByPlaceholderText('*.tmp,*.log')
    fireEvent.change(exclude, { target: { value: '*.bak' } })
    fireEvent.blur(exclude)
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(screen.getByRole('button', { name: 'Submit Job' }))
    refuse(new Error('FAKE: refused'))

    expect(await screen.findByText(/^The run was not started because .*FAKE: refused/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(screen.queryByText(/The run was not started/)).toBeNull()
    expect(screen.getByRole('button', { name: 'Submit Job' })).toBeInTheDocument()
  })
})
