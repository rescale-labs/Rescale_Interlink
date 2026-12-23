import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { act, render, screen, fireEvent, cleanup } from '@testing-library/react'
import { PURTab } from './PURTab'
import { useConfigStore, useJobStore, useRunStore, DEFAULT_JOB_TEMPLATE } from '../../stores'
import { wailsapp } from '../../../wailsjs/go/models'
import type { JobRow } from '../../types/jobs'
import { computeStageStats } from '../../utils/stageStats'

// The shared setup mock stops at the bindings the other tabs call; the export
// path needs the two save bindings, so this file supplies the App module.
const app = vi.hoisted(() => ({
  SaveFile: vi.fn(),
  SaveJobsToCSV: vi.fn(),
  SelectFile: vi.fn(),
  LoadJobFromSGE: vi.fn(),
  ScanDirectory: vi.fn(),
  SelectMultipleFiles: vi.fn(),
  SelectDirectory: vi.fn(),
  GetLocalFilesInfo: vi.fn(),
  UpdateConfig: vi.fn(),
  GetConfig: vi.fn(() => Promise.resolve({})),
  StartBulkRunWithOptions: vi.fn(),
  GetRunStatus: vi.fn(),
  CancelRun: vi.fn(() => Promise.resolve()),
  ResetRun: vi.fn(() => Promise.resolve()),
  GetJobRows: vi.fn(() => Promise.resolve([])),
}))

vi.mock('../../../wailsjs/go/wailsapp/App', () => app)

// The real picker's rows never render in jsdom (FileList virtualizes them), so
// a stand-in answers with two library files.
vi.mock('../widgets/RemoteFilePicker', async () => {
  const { createElement } = await import('react')
  return {
    RemoteFilePicker: ({ isOpen, onSelect }: { isOpen: boolean; onSelect: (ids: string[]) => void }) =>
      isOpen ? createElement('button', { onClick: () => onSelect(['FAKE-1', 'FAKE-2']) }, 'Pick library files') : null,
  }
})

const { scanOptions: initialScanOptions, purRunOptions: initialPURRunOptions } = useJobStore.getState()

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  useJobStore.setState({
    workflowState: 'initial', scannedJobs: [], jobRows: [], errorMessage: '',
    scanOptions: initialScanOptions, purRunOptions: initialPURRunOptions,
  })
  useRunStore.getState().stopPolling()
  useRunStore.setState({ activeRun: null, completedRuns: [], purViewMode: 'auto', queuedJob: null, queueStatus: null })
})

// The scan step of a new batch, scanning for files under a chosen root.
const filesScanStep = () => {
  useJobStore.setState({
    workflowState: 'templateReady',
    workflowPath: 'createNew',
    scanOptions: { ...initialScanOptions, scanMode: 'files', rootDir: '/scratch/cases' },
  })
}

describe('PURTab file scan', () => {
  it('offers Recursive scan in Files mode and sends it with the scan', async () => {
    app.ScanDirectory.mockResolvedValue({ jobs: [], totalCount: 0, matchCount: 0 })
    filesScanStep()

    render(<PURTab />)
    fireEvent.click(screen.getByRole('checkbox', { name: 'Recursive scan' }))
    fireEvent.click(screen.getByRole('button', { name: /Scan to Create Jobs/ }))

    await vi.waitFor(() => expect(app.ScanDirectory).toHaveBeenCalledWith(
      expect.objectContaining({ scanMode: 'files', recursive: true }), expect.anything()))
    // "**" never enters a hidden folder, so that option stays with Folders mode.
    expect(screen.queryByRole('checkbox', { name: 'Include hidden directories' })).toBeNull()
  })
})

// Common Input Files offer what Single Job's inputs do: Add Files, Add Folder,
// the Rescale Library and the list, all editing the one comma-separated value
// the run takes.
describe('PURTab common input files', () => {
  it('adds files, a folder and library files to the value, and lists them', async () => {
    app.SelectMultipleFiles.mockResolvedValue(['/scratch/deck.inp', '/scratch/mats.dat'])
    app.SelectDirectory.mockResolvedValue('/scratch/lib')
    app.GetLocalFilesInfo.mockImplementation(async (paths: string[]) => paths.map((path) => ({
      path, name: path.split('/').pop(), isDir: path === '/scratch/lib', size: 1024, fileCount: 2, modTime: '',
    })))
    filesScanStep()

    render(<PURTab />)
    fireEvent.click(screen.getByRole('button', { name: 'Add Files' }))
    await screen.findByTitle('/scratch/mats.dat')
    fireEvent.click(screen.getByRole('button', { name: 'Add Folder' }))
    await screen.findByText('2 files') // the folder's own count
    fireEvent.click(screen.getByRole('button', { name: 'Browse Rescale Library' }))
    fireEvent.click(screen.getByRole('button', { name: 'Pick library files' }))

    expect(useJobStore.getState().purRunOptions.commonInputFiles)
      .toBe('/scratch/deck.inp,/scratch/mats.dat,/scratch/lib,id:FAKE-1,id:FAKE-2')
    expect(screen.getByText('4 files, 1 folder')).toBeInTheDocument()
    expect(screen.getAllByText('on Rescale')).toHaveLength(2)
    expect(app.GetLocalFilesInfo).not.toHaveBeenCalledWith(expect.arrayContaining(['id:FAKE-1']))
  })

  // The list's sizes are fetched once per entry, so a failed lookup has to be
  // tried again, and a removed entry looked up afresh when it comes back.
  it('retries a failed lookup and looks a re-added entry up again', async () => {
    const info = (size: number, error?: string) =>
      [{ path: '/scratch/deck.inp', name: 'deck.inp', isDir: false, size, fileCount: 0, modTime: '', error }]
    app.SelectMultipleFiles.mockResolvedValue(['/scratch/deck.inp'])
    app.GetLocalFilesInfo.mockResolvedValueOnce(info(0, 'FAKE: no such file'))
      .mockResolvedValueOnce(info(1024)).mockResolvedValueOnce(info(2048))
    filesScanStep()

    render(<PURTab />)
    fireEvent.click(screen.getByRole('button', { name: 'Add Files' }))
    await screen.findByText('cannot be read')
    fireEvent.blur(screen.getByPlaceholderText(/Comma-separated local files/))
    expect(await screen.findAllByText('1 KB')).toHaveLength(2) // the row and the total
    fireEvent.click(screen.getByTitle('Remove'))
    fireEvent.click(screen.getByRole('button', { name: 'Add Files' }))
    expect(await screen.findAllByText('2 KB')).toHaveLength(2)
    expect(app.GetLocalFilesInfo).toHaveBeenCalledTimes(3)
  })

  it('removes an entry and clears the list', () => {
    filesScanStep()
    useJobStore.setState({ purRunOptions: { ...initialPURRunOptions, commonInputFiles: '/scratch/a.dat, id:FAKE-1,/scratch/b.dat' } })

    render(<PURTab />)
    fireEvent.click(screen.getAllByTitle('Remove')[1])
    expect(useJobStore.getState().purRunOptions.commonInputFiles).toBe('/scratch/a.dat,/scratch/b.dat')
    fireEvent.click(screen.getByRole('button', { name: 'Clear All' }))
    expect(useJobStore.getState().purRunOptions.commonInputFiles).toBe('')
  })
})

// The state the Export CSV button lives in: one validated job, ready to run.
const readyToRun = () => {
  useJobStore.setState({
    workflowState: 'jobsValidated',
    scannedJobs: [{ ...DEFAULT_JOB_TEMPLATE, jobName: 'Run_1', directory: '/scratch/Run_1' }],
    jobRows: [],
  })
}

describe('PURTab export to CSV', () => {
  it('shows the refusal when the jobs CSV cannot be written', async () => {
    // What the Go side refuses to write: a local input path the ";"-separated
    // column would reload as a different file.
    const refusal =
      'job "Run_1" has the local input file "/scratch/a;b.inp", which a jobs CSV cannot carry'
    app.SaveFile.mockResolvedValue('/tmp/jobs.csv')
    app.SaveJobsToCSV.mockRejectedValue(new Error(refusal))
    readyToRun()

    render(<PURTab />)
    fireEvent.click(screen.getByRole('button', { name: /export csv/i }))

    expect(await screen.findByText(refusal)).toBeInTheDocument()
  })

  it('shows nothing when the export succeeds', async () => {
    app.SaveFile.mockResolvedValue('/tmp/jobs.csv')
    app.SaveJobsToCSV.mockResolvedValue(undefined)
    readyToRun()

    render(<PURTab />)
    fireEvent.click(screen.getByRole('button', { name: /export csv/i }))

    await vi.waitFor(() => expect(app.SaveJobsToCSV).toHaveBeenCalled())
    expect(screen.queryByText(/cannot carry/)).toBeNull()
  })
})

describe('PURTab loading base job settings', () => {
  it('says why an SGE script could not be loaded', async () => {
    app.SelectFile.mockResolvedValue('/fake/job.sh')
    app.LoadJobFromSGE.mockRejectedValue(new Error('FAKE: not an SGE script'))
    useJobStore.setState({ workflowState: 'pathChosen', workflowPath: 'createNew' })

    render(<PURTab />)
    fireEvent.click(screen.getByRole('button', { name: /Load Existing Base Job Settings/ }))
    fireEvent.click(screen.getByRole('button', { name: 'SGE Script' }))

    expect(await screen.findByText('FAKE: not an SGE script')).toBeInTheDocument()
  })

  // An SGE script is a template like a CSV or JSON one: what it sets is kept,
  // and what it leaves empty takes the template's default.
  it('keeps an SGE script\'s settings and defaults what it leaves empty', async () => {
    app.SelectFile.mockResolvedValue('/fake/job.sh')
    app.LoadJobFromSGE.mockResolvedValue({
      ...DEFAULT_JOB_TEMPLATE, jobName: 'Sim_SGE', coreType: 'FAKE-CORE', coresPerSlot: 8, command: './run.sh', submitMode: '',
    })
    useJobStore.setState({ workflowState: 'pathChosen', workflowPath: 'createNew' })

    render(<PURTab />)
    fireEvent.click(screen.getByRole('button', { name: /Load Existing Base Job Settings/ }))
    fireEvent.click(screen.getByRole('button', { name: 'SGE Script' }))

    await vi.waitFor(() => expect(useJobStore.getState().template.jobName).toBe('Sim_SGE'))
    expect(useJobStore.getState().template).toMatchObject({
      coreType: 'FAKE-CORE', coresPerSlot: 8, command: './run.sh', submitMode: DEFAULT_JOB_TEMPLATE.submitMode,
    })
    useJobStore.setState({ template: DEFAULT_JOB_TEMPLATE })
  })
})

// A run left holding creations the platform never confirmed. Tar and upload
// succeeded; the create call was answered ambiguously and its text sits in the
// row's error, where the results view used to read it as an ordinary failure.
const unconfirmedRow = (jobName: string, index = 1): JobRow => ({
  index,
  directory: `/scratch/${jobName}`,
  jobName,
  tarStatus: 'completed',
  uploadStatus: 'completed',
  uploadProgress: 100,
  createStatus: 'indeterminate',
  submitStatus: 'indeterminate',
  status: 'indeterminate',
  jobId: '',
  error: 'job may exist: the platform accepted the request but the answer was lost',
})

const doneRow = (jobName: string, index = 2): JobRow => ({
  ...unconfirmedRow(jobName, index),
  createStatus: 'completed',
  submitStatus: 'completed',
  status: 'completed',
  jobId: 'job-123',
  error: '',
})

// An ordinary failure: the create call came back with a refusal.
const failedRow = (jobName: string, index = 3): JobRow => ({
  ...unconfirmedRow(jobName, index),
  createStatus: 'failed',
  submitStatus: 'failed',
  status: 'failed',
  error: 'create rejected: invalid analysis code',
})

describe('PURTab results for unconfirmed creations', () => {
  it('names the unconfirmed creations instead of reporting a clean completion', () => {
    useRunStore.setState({
      activeRun: {
        runId: 'run_1',
        runType: 'pur',
        startTime: Date.now(),
        status: 'unconfirmed',
        totalJobs: 2,
        completedJobs: 0,
        failedJobs: 0,
        unconfirmedJobs: 2,
        durationMs: 1000,
        jobRows: [unconfirmedRow('Run_1'), unconfirmedRow('Run_2', 2)],
        pipelineStageStats: computeStageStats([]),
        pipelineLogs: [],
      },
      purViewMode: 'auto',
    })
    useJobStore.setState({ workflowState: 'completed' })

    render(<PURTab />)

    expect(screen.getByText(/2 job\(s\) could not be confirmed as created/)).toBeInTheDocument()
    expect(screen.getByText(/--recreate-indeterminate/)).toBeInTheDocument()
    expect(screen.queryByText('Pipeline Complete!')).toBeNull()
  })

  it('does not claim the platform took the request, and says the flag is batch-wide', () => {
    useJobStore.setState({
      workflowState: 'completed',
      jobRows: [unconfirmedRow('Run_1'), unconfirmedRow('Run_2', 2)],
    })

    render(<PURTab />)

    // The notice's own opening claim; a row's error text is the backend's.
    expect(screen.queryByText(/^The platform accepted the request/)).toBeNull()
    expect(screen.getByText(/may or may not have reached the platform/)).toBeInTheDocument()
    expect(screen.getByText(/creates every unconfirmed job in the batch/)).toBeInTheDocument()
  })

  it('leaves the unconfirmed creations out of the failure panel', () => {
    useJobStore.setState({
      workflowState: 'completed',
      jobRows: [unconfirmedRow('Run_1'), unconfirmedRow('Run_2', 2)],
    })

    render(<PURTab />)

    expect(screen.queryByRole('button', { name: /jobs? failed/i })).toBeNull()
  })

  // Control for the assertion above: the same query finds the panel when the
  // run really did fail, so its absence there is evidence and not a blind spot.
  it('still shows the failure panel for an ordinary failure', () => {
    useJobStore.setState({
      workflowState: 'completed',
      jobRows: [failedRow('Run_1'), doneRow('Run_2')],
    })

    render(<PURTab />)

    expect(screen.getByRole('button', { name: /jobs? failed/i })).toHaveTextContent('1 job failed')
  })

  it('does not count the ambiguity as a failure in the fallback tally', () => {
    useJobStore.setState({
      workflowState: 'completed',
      jobRows: [unconfirmedRow('Run_1'), doneRow('Run_2')],
    })

    render(<PURTab />)

    expect(screen.getByText(/1 job\(s\) could not be confirmed as created/)).toBeInTheDocument()
    expect(screen.getByText(/1 succeeded, 0 failed/)).toBeInTheDocument()
  })

  it('leaves an ordinary completed run alone', () => {
    useJobStore.setState({
      workflowState: 'completed',
      jobRows: [doneRow('Run_1')],
    })

    render(<PURTab />)

    expect(screen.getByText('Pipeline Complete!')).toBeInTheDocument()
    expect(screen.queryByText(/could not be confirmed as created/)).toBeNull()
  })

  // A job that failed and then completed keeps its old error in the row: it is
  // done, not failed, in the tally and the failure panel, as in the run view.
  it('counts a completed job with an old error as done', () => {
    useJobStore.setState({
      workflowState: 'completed',
      jobRows: [{ ...doneRow('Run_1'), error: 'FAKE earlier upload failure' }],
    })

    render(<PURTab />)

    expect(screen.getByText('Pipeline Complete!')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /jobs? failed/i })).toBeNull()
  })
})

it.each(['auto', 'monitor', 'configure'] as const)('PURTab does not call a run without a result complete (%s view)', (purViewMode) => {
  useRunStore.getState().registerRun('run_1', 'pur', 1, [{ ...doneRow('Run_1'), submitStatus: 'pending', jobId: '' }])
  useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, status: 'interrupted' }, purViewMode }))
  useJobStore.setState({ workflowState: 'executing' })

  render(<PURTab />)

  expect(screen.getByText('Pipeline Ended without a Result')).toBeInTheDocument()
  if (purViewMode === 'monitor') fireEvent.click(screen.getByRole('button', { name: 'View Results' }))
  expect(screen.getByText(/^The run ended without reporting a result\. Check Activity Logs/)).toBeInTheDocument()
})

it('PURTab goes from the results to the first step on Start New Pipeline', async () => {
  app.GetRunStatus.mockResolvedValue({ state: 'completed' })
  useRunStore.getState().registerRun('run_1', 'pur', 1, [doneRow('Run_1')])
  useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, status: 'completed' } }))
  render(<PURTab />)
  fireEvent.click(screen.getByRole('button', { name: 'Start New Pipeline' }))

  expect(await screen.findByText('How would you like to configure jobs?')).toBeInTheDocument()
  await vi.waitFor(() => expect(app.ResetRun).toHaveBeenCalledTimes(1))
})

describe('PURTab while a cancelled run is stopping', () => {
  const stopping = /^The cancelled run is still stopping: /
  const cancel = () => useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, status: 'cancelled' } }))
  beforeEach(() => {
    app.GetRunStatus.mockResolvedValue({ state: 'running' })
    useRunStore.getState().registerRun('run_1', 'pur', 1, [doneRow('Run_1')])
  })

  it('leaves the backend alone on Start New Pipeline', async () => {
    cancel()
    render(<PURTab />)
    fireEvent.click(screen.getByRole('button', { name: 'Start New Pipeline' }))

    expect(await screen.findByText('How would you like to configure jobs?')).toBeInTheDocument()
    expect(app.ResetRun).not.toHaveBeenCalled()
    expect(useRunStore.getState().activeRun).toMatchObject({ runId: 'run_1', status: 'cancelled' })
    expect(screen.getByText(stopping)).toBeInTheDocument()
  })

  it.each([['Run Results', 'auto'], ['Run Monitor', 'monitor']] as const)('says so in the %s until it has ended', (page, purViewMode) => {
    useRunStore.setState({ purViewMode })
    render(<PURTab />)
    expect(screen.queryByText(stopping)).toBeNull()
    act(cancel)
    expect(screen.getByText(page)).toBeInTheDocument()
    expect(screen.getByText(stopping)).toBeInTheDocument()

    act(() => useRunStore.setState({
      completedRuns: [{
        runId: 'run_1', runType: 'pur', startTime: 0, totalJobs: 1, completedJobs: 1, failedJobs: 0, unconfirmedJobs: 0,
        durationMs: 1000, jobRows: [doneRow('Run_1')], finalStatus: 'cancelled',
      }],
    }))
    expect(screen.getByText(page)).toBeInTheDocument()
    expect(screen.queryByText(stopping)).toBeNull()
  })
})

// The queue starts it half a second after a PUR run has ended, results on screen or not.
describe('PURTab with a single job that runs after a PUR run', () => {
  const singleJobRuns = () => {
    useJobStore.setState({ workflowState: 'completed' })
    useRunStore.getState().registerRun('single_2', 'single', 1, [doneRow('Sim_A')])
    render(<PURTab />)
  }

  it.each([
    ['failed', failedRow('Run_1'), 'Pipeline Complete with Errors', /^1 job failed/],
    ['unconfirmed', unconfirmedRow('Run_1'), 'Pipeline Finished with Unconfirmed Creations', /1 job\(s\) could not be confirmed as created/],
    ['cancelled', doneRow('Run_1'), 'Pipeline Cancelled', /1 succeeded, 0 failed, 0 cancelled/],
    ['interrupted', { ...doneRow('Run_1'), submitStatus: 'pending' }, 'Pipeline Ended without a Result', /^The run ended without reporting a result/],
  ] as const)('keeps the results of the PUR run on screen when that is %s', (finalStatus, jobRow, headline, detail) => {
    const ended = {
      startTime: 0, totalJobs: 1, completedJobs: finalStatus === 'cancelled' ? 1 : 0, failedJobs: finalStatus === 'failed' ? 1 : 0,
      unconfirmedJobs: finalStatus === 'unconfirmed' ? 1 : 0, durationMs: 1000, jobRows: [jobRow], finalStatus,
    }
    useRunStore.setState({
      completedRuns: [
        { ...ended, runId: 'single_1', runType: 'single', finalStatus: 'completed' },
        { ...ended, runId: 'run_1', runType: 'pur' },
        { ...ended, runId: 'run_0', runType: 'pur', finalStatus: 'completed' },
      ],
    })
    singleJobRuns()

    expect(screen.getByText(headline)).toBeInTheDocument()
    expect(screen.getByText(detail)).toBeInTheDocument()
  })

  it('does not take its end for that of a pipeline that is being started', async () => {
    app.StartBulkRunWithOptions.mockReturnValueOnce(new Promise(() => {}))
    useRunStore.getState().registerRun('single_2', 'single', 1, [doneRow('Sim_A')])
    useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, status: 'completed' } }))
    useJobStore.setState({ workflowState: 'jobsValidated', scannedJobs: [{ ...DEFAULT_JOB_TEMPLATE }] })
    render(<PURTab />)
    fireEvent.click(screen.getByRole('button', { name: 'Start Pipeline' }))

    expect(await screen.findByText('Pipeline Running')).toBeInTheDocument()
  })

  it('leaves it running on Start New Pipeline', async () => {
    singleJobRuns()
    fireEvent.click(screen.getByRole('button', { name: 'Start New Pipeline' }))

    await vi.waitFor(() => expect(useJobStore.getState().workflowState).toBe('initial'))
    expect(app.ResetRun).not.toHaveBeenCalled()
    expect(useRunStore.getState().activeRun).toMatchObject({ runId: 'single_2', status: 'active' })
  })
})

it('PURTab stays on the step with its jobs when the backend refuses a start, and says why', async () => {
  app.StartBulkRunWithOptions.mockRejectedValueOnce('FAKE: the new connection settings are not in use yet')
  useJobStore.setState({ workflowState: 'jobsValidated', scannedJobs: [{ ...DEFAULT_JOB_TEMPLATE }] })

  render(<PURTab />)
  fireEvent.click(screen.getByRole('button', { name: 'Start Pipeline' }))

  expect(await screen.findByText('The run was not started: FAKE: the new connection settings are not in use yet')).toBeInTheDocument()
  expect(screen.getByText('1 job validated')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Start Pipeline' })).toBeInTheDocument()
})

// Cancel waits five seconds for the end of its run, and the queued one has started by then.
it('PURTab cancels one run, not the queued one that follows it', async () => {
  vi.useFakeTimers()
  try {
    useRunStore.getState().registerRun('run_1', 'pur', 1, [doneRow('Run_1')])
    useRunStore.setState({ purViewMode: 'monitor' })
    render(<PURTab />)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel Pipeline' }))
    act(() => useRunStore.getState().registerRun('run_2', 'pur', 1, [doneRow('Run_2')]))
    await act(() => vi.advanceTimersByTimeAsync(6000))

    expect(app.CancelRun).toHaveBeenCalledTimes(1)
    expect(useRunStore.getState().activeRun).toMatchObject({ runId: 'run_2', status: 'active' })
  } finally {
    vi.useRealTimers()
  }
})

describe('PURTab with a queued run', () => {
  const jobs = ['Run_1', 'Run_2'].map((jobName) => ({ ...DEFAULT_JOB_TEMPLATE, jobName }))
  // The run before it has finished, and its results are on screen.
  const refused = () => {
    app.GetRunStatus.mockResolvedValue({ state: 'idle' })
    useRunStore.getState().registerRun('run_0', 'pur', 1, [])
    useRunStore.setState((s) => ({
      activeRun: { ...s.activeRun!, status: 'completed' }, queueStatus: 'queued',
      queuedJob: { runType: 'pur', source: jobs, input: { jobs, opts: initialPURRunOptions as wailsapp.PURRunOptionsDTO } },
    }))
    app.StartBulkRunWithOptions.mockReset().mockRejectedValueOnce('FAKE: refused').mockImplementationOnce(async () => {
      app.GetRunStatus.mockResolvedValue({ state: 'running' })
      return 'run_1'
    })
    render(<PURTab />)
    expect(screen.getByText('Run Results')).toBeInTheDocument()
    useRunStore.getState().startQueuedAgain() // what the end of a run does
    return screen.findByText('Queue failed: FAKE: refused')
  }

  it('says so above the steps and starts its jobs again on request', async () => {
    await refused()
    expect(screen.getByText('The 2 queued jobs are kept.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Start Again' }))

    await vi.waitFor(() => expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(2))
    expect(app.StartBulkRunWithOptions).toHaveBeenLastCalledWith(jobs, initialPURRunOptions)
    await vi.waitFor(() => expect(screen.queryByText(/^Queue failed/)).toBeNull())
  })

  it('says that it is starting until it has started, also when another step is open', async () => {
    await refused()
    act(() => useJobStore.setState({ workflowState: 'pathChosen' }))
    fireEvent.click(screen.getByRole('button', { name: 'Start Again' }))

    expect(screen.getByText('Starting the 2 queued jobs…')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Discard' })).toBeNull()
    expect(await screen.findByText('The queued run has started.')).toBeInTheDocument()
  })

  it('says that it waits for another run, and lets it go then too', async () => {
    await refused()
    act(() => useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, status: 'active' } })))
    fireEvent.click(screen.getByRole('button', { name: 'Start Again' }))
    expect(screen.getByText('The 2 queued jobs will start when the current run ends.')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    expect(screen.queryByText(/2 queued jobs/)).toBeNull()
    expect(useRunStore.getState().queuedJob).toBeNull()
  })

  it.each([
    ['PUR Pipeline In Progress', 'active', 'auto'],
    ['Run Monitor', 'active', 'monitor'],
    ['Run Results', 'completed', 'auto'],
  ] as const)('is on the %s page as well', (page, status, purViewMode) => {
    useRunStore.getState().registerRun('run_0', 'pur', 1, [])
    useRunStore.setState((s) => ({
      activeRun: { ...s.activeRun!, status }, purViewMode, queueStatus: 'queued',
      queuedJob: { runType: 'pur', source: jobs, input: { jobs, opts: initialPURRunOptions as wailsapp.PURRunOptionsDTO } },
    }))
    render(<PURTab />)

    expect(screen.getByText(page)).toBeInTheDocument()
    expect(screen.getByText('The 2 queued jobs will start when the current run ends.')).toBeInTheDocument()
  })

  it.each([
    ['queued', 'Run Queued'],
    ['failed: FAKE: refused', 'Queue Run'],
  ])('lets no second run be queued while one is %s', (queueStatus, label) => {
    useRunStore.getState().registerRun('run_0', 'single', 1, [])
    useRunStore.setState({
      queueStatus,
      queuedJob: { runType: 'pur', source: jobs, input: { jobs, opts: initialPURRunOptions as wailsapp.PURRunOptionsDTO } },
    })
    useJobStore.setState({ workflowState: 'jobsValidated', scannedJobs: [{ ...DEFAULT_JOB_TEMPLATE }] })
    render(<PURTab />)

    expect(screen.getByRole('button', { name: label })).toBeDisabled()
  })

  it('lets it go on Discard', async () => {
    await refused()
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))

    expect(screen.queryByText(/^Queue failed/)).toBeNull()
    expect(useRunStore.getState().queuedJob).toBeNull()
  })
})

describe('PURTab starting a run whose settings were refused', () => {
  // The finished run turns the step into 'completed' while the start waits.
  it('shows why with an earlier run still in the monitor', async () => {
    let refuse!: (err: Error) => void
    app.UpdateConfig.mockReturnValueOnce(new Promise((_, reject) => { refuse = reject }))
    useConfigStore.setState({ config: new wailsapp.ConfigDTO({ tarWorkers: 4 }) })
    useJobStore.setState({ workflowState: 'jobsValidated', scannedJobs: [{ ...DEFAULT_JOB_TEMPLATE }] })
    useRunStore.getState().registerRun('run_0', 'pur', 1, [])
    useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, status: 'completed' }, purViewMode: 'configure' }))

    render(<PURTab />)
    fireEvent.blur(screen.getAllByRole('spinbutton')[0])
    fireEvent.click(screen.getByRole('button', { name: 'Start Pipeline' }))
    await vi.waitFor(() => expect(useJobStore.getState().workflowState).toBe('completed'))
    refuse(new Error('FAKE: refused'))

    expect(await screen.findByText(/^The run was not started because .*FAKE: refused/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Start Pipeline' })).toBeInTheDocument()
  })

  it('stays on the step with the settings and shows why nothing started', async () => {
    let refuse!: (err: Error) => void
    app.UpdateConfig.mockReturnValueOnce(new Promise((_, reject) => { refuse = reject }))
    useConfigStore.setState({ config: new wailsapp.ConfigDTO({ tarWorkers: 4 }) })
    useJobStore.setState({ workflowState: 'jobsValidated', scannedJobs: [{ ...DEFAULT_JOB_TEMPLATE }] })

    render(<PURTab />)
    const [tarWorkers] = screen.getAllByRole('spinbutton')
    fireEvent.change(tarWorkers, { target: { value: '-1' } })
    fireEvent.blur(tarWorkers)
    fireEvent.click(screen.getByRole('button', { name: 'Start Pipeline' }))
    refuse(new Error('tar_workers must be at least 1 (got -1)'))

    expect(await screen.findByText(/^The run was not started because .*tar_workers must be at least 1/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Start Pipeline' })).toBeInTheDocument()
    expect(screen.getAllByRole('spinbutton')[0]).toHaveValue(-1)
    expect(app.StartBulkRunWithOptions).not.toHaveBeenCalled()
  })
})
