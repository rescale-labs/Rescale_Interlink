import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useConfigStore } from './configStore'
import { DEFAULT_JOB_TEMPLATE, useJobStore } from './jobStore'
import { useRunStore } from './runStore'
import { useSingleJobStore } from './singleJobStore'
import type { QueuedJob } from '../types/run'
import { wailsapp } from '../../wailsjs/go/models'

const runtime = vi.hoisted(() => ({ handlers: new Map<string, (data: unknown) => void>() }))
vi.mock('../../wailsjs/runtime/runtime', () => ({
  EventsOn: (name: string, cb: (data: unknown) => void) => {
    runtime.handlers.set(name, cb)
    return () => {}
  },
}))

const app = vi.hoisted(() => ({
  UpdateConfig: vi.fn(),
  SaveConfig: vi.fn(),
  GetConfig: vi.fn((): Promise<Record<string, unknown>> => Promise.resolve({})),
  GetCredentialSource: vi.fn(() => Promise.resolve({})),
  ClearSavedAPIKey: vi.fn(() => Promise.resolve({ credentialSource: {} })),
  StartBulkRunWithOptions: vi.fn(() => Promise.resolve('run_1')),
  StartSingleJob: vi.fn(() => Promise.resolve('single_1')),
  GetRunStatus: vi.fn(() => Promise.resolve({ state: 'idle' })),
  GetJobRows: vi.fn(() => Promise.resolve([])),
  CancelRun: vi.fn(() => Promise.resolve()),
  ResetRun: vi.fn(() => Promise.resolve()),
}))
vi.mock('../../wailsjs/go/wailsapp/App', () => app)

const job = { ...DEFAULT_JOB_TEMPLATE, jobName: 'job_1' }

// Queues a run behind an active one, which then ends: the queued run starts by itself.
const startQueued = (queuedJob: ReturnType<typeof useRunStore.getState>['queuedJob']) => {
  useRunStore.getState().setupEventListeners()
  useRunStore.getState().registerRun('run_0', 'pur', 1, [])
  useRunStore.setState({ queuedJob })
  runtime.handlers.get('interlink:complete')!({ totalJobs: 1, successJobs: 1, failedJobs: 0, unconfirmedJobs: 0 })
}

// Every way a run starts, the call it makes, and where it says why it did not.
const starts = [
  {
    name: 'Start Pipeline',
    start: () => {
      useJobStore.setState({ workflowState: 'jobsValidated', scannedJobs: [job], jobRows: [] })
      void useJobStore.getState().startBulkRun()
    },
    call: app.StartBulkRunWithOptions,
    refusal: () => useJobStore.getState().errorMessage,
    prepareNew: () => useJobStore.getState().reset(),
    again: () => void useJobStore.getState().startBulkRun(),
    step: () => useJobStore.getState().workflowState,
    stepAfterRefusal: 'jobsValidated',
  },
  {
    name: 'Submit Job',
    start: () => {
      useSingleJobStore.setState({ state: 'inputsReady', job, inputMode: 'directory', directory: '/scratch/a' })
      void useSingleJobStore.getState().submitJob()
    },
    call: app.StartSingleJob,
    refusal: () => useSingleJobStore.getState().startError,
    prepareNew: () => useSingleJobStore.getState().reset(),
    again: () => void useSingleJobStore.getState().submitJob(),
    step: () => useSingleJobStore.getState().state,
    stepAfterRefusal: 'inputsReady',
  },
  {
    name: 'a queued PUR run',
    start: () => startQueued({
      runType: 'pur',
      source: [],
      input: { jobs: [job], opts: useJobStore.getState().purRunOptions as wailsapp.PURRunOptionsDTO },
    }),
    call: app.StartBulkRunWithOptions,
    refusal: () => useRunStore.getState().queueStatus,
    again: () => useRunStore.getState().startQueuedAgain(),
    step: () => useRunStore.getState().queuedJob !== null, // whether its jobs are kept
    stepAfterRefusal: true,
  },
  {
    name: 'a queued single job',
    start: () => startQueued({ runType: 'single', input: { job } as wailsapp.SingleJobInputDTO }),
    call: app.StartSingleJob,
    refusal: () => useRunStore.getState().queueStatus,
    again: () => useRunStore.getState().startQueuedAgain(),
    step: () => useRunStore.getState().queuedJob !== null, // whether its jobs are kept
    stepAfterRefusal: true,
  },
]

// Holds back one answer of the backend until the test gives it.
function held(call: typeof app.UpdateConfig) {
  let answer!: { ok: () => void; error: (err: Error) => void }
  call.mockReturnValueOnce(new Promise<void>((resolve, reject) => {
    answer = { ok: resolve, error: reject }
  }))
  return answer
}

// Leaving a settings field saves the settings and drops the promise, so a
// rejection nothing handles would fail these tests.
function editAndLeaveField() {
  useConfigStore.getState().updateConfig({ tarWorkers: 8 })
  void useConfigStore.getState().saveConfig()
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.clearAllMocks()
  app.UpdateConfig.mockResolvedValue(undefined)
  app.SaveConfig.mockResolvedValue(undefined)
  app.GetConfig.mockResolvedValue({ tarWorkers: 4 })
  app.GetRunStatus.mockResolvedValue({ state: 'idle' })
  useConfigStore.setState({ config: new wailsapp.ConfigDTO({ tarWorkers: 4 }), _lastSave: Promise.resolve(null) })
})

afterEach(() => {
  useRunStore.getState().stopPolling()
  useRunStore.setState({
    activeRun: null, completedRuns: [], queuedJob: null, queueStatus: null, _eventListenersSetup: false, _queuedFor: null,
  })
  useJobStore.setState({ workflowState: 'initial', errorMessage: '', scannedJobs: [] })
  useSingleJobStore.getState().reset()
  vi.useRealTimers()
})

describe.each(starts)('$name and the settings', ({ start, call, refusal, step, stepAfterRefusal }) => {
  it('starts only once the settings in flight are applied', async () => {
    const apply = held(app.UpdateConfig)
    editAndLeaveField()
    start()
    await vi.advanceTimersByTimeAsync(1000)
    expect(call).not.toHaveBeenCalled()

    apply.ok()
    await vi.advanceTimersByTimeAsync(0)
    expect(call).toHaveBeenCalledTimes(1)
    expect(app.UpdateConfig).toHaveBeenCalledTimes(1) // no second save
  })

  // The backend holds the settings on screen by then, and runs with those.
  it('does not wait for the settings to be written to disk, nor mind when that fails', async () => {
    const write = held(app.SaveConfig)
    editAndLeaveField()
    start()
    await vi.advanceTimersByTimeAsync(1000)
    expect(call).toHaveBeenCalledTimes(1)

    write.error(new Error('FAKE: read-only config.csv'))
    await vi.advanceTimersByTimeAsync(0)
    expect(refusal() ?? '').not.toContain('FAKE')
  })

  it('does not start when the settings in flight are refused, and says why', async () => {
    const apply = held(app.UpdateConfig)
    editAndLeaveField()
    start()
    await vi.advanceTimersByTimeAsync(1000)
    apply.error(new Error('tar_workers must be at least 1 (got -1)'))
    await vi.advanceTimersByTimeAsync(0)

    expect(call).not.toHaveBeenCalled()
    expect(refusal()).toContain('tar_workers must be at least 1 (got -1)')
    expect(step()).toBe(stepAfterRefusal)
  })
})

it.each(starts.slice(0, 2))('$name refused after a new one was prepared leaves that alone', async ({ start, prepareNew, refusal, step }) => {
  const apply = held(app.UpdateConfig)
  editAndLeaveField()
  start()
  prepareNew!()
  apply.error(new Error('FAKE: refused'))
  await vi.advanceTimersByTimeAsync(0)

  expect(step()).toBe('initial')
  expect(refusal() ?? '').toBe('')
})

it('a start waits for a save begun while it was waiting', async () => {
  const [first, second] = [held(app.UpdateConfig), held(app.UpdateConfig)]
  editAndLeaveField()
  starts[0].start()
  editAndLeaveField()
  first.ok()
  await vi.advanceTimersByTimeAsync(0)
  expect(app.StartBulkRunWithOptions).not.toHaveBeenCalled()

  second.error(new Error('FAKE: refused'))
  await vi.advanceTimersByTimeAsync(0)
  expect(app.StartBulkRunWithOptions).not.toHaveBeenCalled()
  expect(useJobStore.getState().errorMessage).toContain('FAKE: refused')
})

it.each(['tar_workers', 'upload_workers', 'job_workers'])('a refusal of %s says where its field is', async (key) => {
  app.UpdateConfig.mockRejectedValueOnce(`${key} must be at least 1 (got -4)`)
  editAndLeaveField()

  expect(await useConfigStore.getState().waitForSave()).toBe(
    `The run was not started because the settings were not accepted: ${key} must be at least 1 (got -4). ` +
    'Correct it in the PUR tab, under Pipeline Settings on the scan and start steps, ' +
    'leave the settings field to apply it, then start the run again.')
})

// A refusal is quicker than a click, so it is often in by the time Start is
// handled. The field still shows the refused value then.
describe('settings refused before the start', () => {
  const refuseSettings = async () => {
    app.UpdateConfig.mockRejectedValueOnce(new Error('FAKE: refused'))
    editAndLeaveField()
    await vi.advanceTimersByTimeAsync(0)
  }

  it('stop it until settings are applied, also by a save that fails to write them', async () => {
    await refuseSettings()
    starts[0].start()
    await vi.advanceTimersByTimeAsync(0)
    expect(app.StartBulkRunWithOptions).not.toHaveBeenCalled()

    app.SaveConfig.mockRejectedValueOnce(new Error('FAKE: disk full'))
    await expect(useConfigStore.getState().saveConfig()).rejects.toThrow('FAKE: disk full')
    starts[0].start()
    await vi.advanceTimersByTimeAsync(0)
    expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(1)
    expect(useJobStore.getState().errorMessage).toBe('')
  })

  // Both show the backend's own settings again.
  it.each(['fetchConfig', 'clearSavedAPIKey'] as const)('are forgotten after %s', async (readBack) => {
    await refuseSettings()
    expect(await useConfigStore.getState().waitForSave()).toContain('FAKE: refused')
    await useConfigStore.getState()[readBack]()

    expect(await useConfigStore.getState().waitForSave()).toBeNull()
  })

  it.each(['loadCSV', 'createNew'] as const)('are not mentioned any more after Back (%s)', (workflowPath) => {
    useJobStore.setState({ workflowState: 'jobsValidated', workflowPath, errorMessage: 'FAKE: refused' })
    useJobStore.getState().goBack()

    expect(useJobStore.getState().errorMessage).toBe('')
  })
})

// For example while a new API key's client is still being built.
it.each(starts)('$name rejected by the backend keeps its jobs and can be made again', async (s) => {
  s.call.mockRejectedValueOnce('FAKE: not in use yet')
  s.start()
  await vi.advanceTimersByTimeAsync(1000)
  expect(s.refusal()).toContain('FAKE: not in use yet')
  expect(s.step()).toBe(s.stepAfterRefusal)

  s.again()
  await vi.advanceTimersByTimeAsync(1000)
  expect(s.call).toHaveBeenCalledTimes(2)
  expect(s.call.mock.calls[1]).toEqual(s.call.mock.calls[0])
  expect(useRunStore.getState().activeRun?.runId).toBe(await s.call.mock.results[1].value)
  expect(useRunStore.getState().queuedJob).toBeNull()
})

it.each(starts.slice(0, 2))('$name refused by a cancelled run that is still stopping says so', async (s) => {
  const refused = async () => {
    s.call.mockRejectedValueOnce('a run is already in progress')
    s.start()
    await vi.advanceTimersByTimeAsync(0)
    return s.refusal()
  }
  expect(await refused()).toMatch(/was not started: a run is already in progress$/)

  app.GetRunStatus.mockResolvedValue({ state: 'running' })
  useRunStore.getState().registerRun('run_0', 'pur', 1, [])
  void useRunStore.getState().cancelRun()
  expect(await refused()).toMatch(
    /was not started: a run is already in progress\. The run you cancelled is still stopping: start again once it has stopped/)
  expect(s.step()).toBe(s.stepAfterRefusal)
})

describe('a queued run starts when the run before it ends', () => {
  const run0 = () => {
    useRunStore.getState().setupEventListeners()
    useRunStore.getState().registerRun('run_0', 'pur', 1, [])
    useRunStore.setState({
      queuedJob: { runType: 'pur', source: [], input: { jobs: [job], opts: {} as wailsapp.PURRunOptionsDTO } }, queueStatus: 'queued',
    })
  }

  it('without a completion event', async () => {
    run0()
    useRunStore.getState().startPolling(3000) // GetRunStatus says idle
    await vi.advanceTimersByTimeAsync(10_000)

    expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(1)
    expect(useRunStore.getState().activeRun?.runId).toBe('run_1')
  })

  it('once, when the completion event comes after a poll has seen the end', async () => {
    run0()
    useRunStore.getState().startPolling(3000)
    await vi.advanceTimersByTimeAsync(0)
    runtime.handlers.get('interlink:complete')!({ totalJobs: 1, successJobs: 1, failedJobs: 0, unconfirmedJobs: 0 })
    app.StartBulkRunWithOptions.mockReturnValueOnce(new Promise((r) => setTimeout(() => r('run_1'), 2000)))
    await vi.advanceTimersByTimeAsync(10_000)

    expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(1)
  })

  it('cancelled, and is still running when the cancel has finished', async () => {
    run0()
    void useRunStore.getState().cancelRun()
    runtime.handlers.get('interlink:complete')!({ totalJobs: 1, successJobs: 0, failedJobs: 0, unconfirmedJobs: 0 })
    await vi.advanceTimersByTimeAsync(400)
    app.StartBulkRunWithOptions.mockImplementationOnce(() => {
      app.GetRunStatus.mockResolvedValue({ state: 'running' })
      return Promise.resolve('run_1')
    })
    await vi.advanceTimersByTimeAsync(10_000)
    app.GetRunStatus.mockResolvedValue({ state: 'idle' })

    expect(useRunStore.getState().activeRun).toMatchObject({ runId: 'run_1', status: 'active' })
  })

  // Accepted by the backend a moment before the results of the run before are left.
  it('and is not reset with it', async () => {
    run0()
    runtime.handlers.get('interlink:complete')!({ totalJobs: 1, successJobs: 1, failedJobs: 0, unconfirmedJobs: 0 })
    let started!: (runId: string) => void
    app.StartBulkRunWithOptions.mockReturnValueOnce(new Promise((r) => { started = r }))
    await vi.advanceTimersByTimeAsync(500)
    app.GetRunStatus.mockResolvedValue({ state: 'running' })
    const cleared = useRunStore.getState().clearActiveRun()
    started('run_1')
    await cleared

    expect(app.ResetRun).not.toHaveBeenCalled()
    expect(useRunStore.getState().activeRun).toMatchObject({ runId: 'run_1', status: 'active' })
  })

  it('cancelled before its pipeline began', async () => {
    run0()
    void useRunStore.getState().cancelRun()
    await vi.advanceTimersByTimeAsync(10_000)

    expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(1)
  })

  it('cancelled, however long its pipeline takes to stop, and is listed once', async () => {
    app.GetRunStatus.mockResolvedValue({ state: 'running' })
    run0()
    void useRunStore.getState().cancelRun()
    await vi.advanceTimersByTimeAsync(60_000)
    expect(useRunStore.getState().queueStatus).toBe('queued')

    app.GetRunStatus.mockResolvedValue({ state: 'idle' })
    runtime.handlers.get('interlink:complete')!({ totalJobs: 1, successJobs: 0, failedJobs: 0, unconfirmedJobs: 0 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(1)
    expect(useRunStore.getState().completedRuns.filter((r) => r.runId === 'run_0')).toHaveLength(1)
  })
})

describe('a queued run that was refused', () => {
  const queuedPUR = starts[2]
  const endRun = () => runtime.handlers.get('interlink:complete')!({ totalJobs: 1, successJobs: 1, failedJobs: 0, unconfirmedJobs: 0 })
  const refuseQueued = async () => {
    app.StartBulkRunWithOptions.mockRejectedValueOnce('FAKE: refused')
    queuedPUR.start()
    await vi.advanceTimersByTimeAsync(1000)
  }

  it('does not start by itself when another run ends, only when asked to', async () => {
    await refuseQueued()
    useRunStore.getState().registerRun('run_other', 'single', 1, [])
    endRun()
    await vi.advanceTimersByTimeAsync(10_000)
    expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(1)

    // Asked behind an active run, it takes its place in the queue again.
    useRunStore.getState().registerRun('run_third', 'single', 1, [])
    useRunStore.getState().startQueuedAgain()
    await vi.advanceTimersByTimeAsync(10_000)
    expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(1)
    endRun()
    await vi.advanceTimersByTimeAsync(1000)
    expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(2)
  })

  it('waits for a cancelled run that is still stopping when asked to start', async () => {
    await refuseQueued()
    app.GetRunStatus.mockResolvedValue({ state: 'running' })
    useRunStore.getState().registerRun('run_other', 'pur', 1, [])
    void useRunStore.getState().cancelRun()
    useRunStore.getState().startQueuedAgain()
    await vi.advanceTimersByTimeAsync(60_000)
    expect(useRunStore.getState().queueStatus).toBe('queued')

    app.GetRunStatus.mockResolvedValue({ state: 'idle' })
    endRun()
    await vi.advanceTimersByTimeAsync(1000)
    expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(2)
  })

  describe('for a change of account', () => {
    const queueBehindRun0 = () => {
      useRunStore.getState().setupEventListeners()
      useRunStore.getState().registerRun('run_0', 'single', 1, [])
      useRunStore.getState().setQueuedJob({ runType: 'pur', source: [], input: { jobs: [job], opts: {} as wailsapp.PURRunOptionsDTO } })
    }

    // It would go to another account, with nobody asked.
    it.each(['apiKey', 'apiBaseUrl'])('(%s) starts with the new one when asked to', async (setting) => {
      queueBehindRun0()
      await vi.advanceTimersByTimeAsync(0)
      app.GetConfig.mockResolvedValue({ tarWorkers: 4, [setting]: 'FAKE-B' })
      endRun()
      await vi.advanceTimersByTimeAsync(10_000)
      expect(app.StartBulkRunWithOptions).not.toHaveBeenCalled()
      expect(useRunStore.getState().queueStatus).toMatch(/^failed: the API key or platform was changed/)
      expect(useRunStore.getState().queuedJob).not.toBeNull()

      useRunStore.getState().startQueuedAgain()
      await vi.advanceTimersByTimeAsync(1000)
      expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(1)
    })

    it('is kept when the settings could not be read as it was queued', async () => {
      app.GetConfig.mockRejectedValueOnce('FAKE: no settings')
      queueBehindRun0()
      endRun()
      await vi.advanceTimersByTimeAsync(1000)
      expect(app.StartBulkRunWithOptions).not.toHaveBeenCalled()
      expect(useRunStore.getState().queueStatus).toBe('failed: FAKE: no settings')
    })

    it('is not refused when the change was only being applied as it was queued', async () => {
      const apply = held(app.UpdateConfig)
      editAndLeaveField()
      queueBehindRun0()
      await vi.advanceTimersByTimeAsync(0)
      app.GetConfig.mockResolvedValue({ tarWorkers: 4, apiKey: 'FAKE-B' })
      apply.ok()
      endRun()
      await vi.advanceTimersByTimeAsync(1000)
      expect(app.StartBulkRunWithOptions).toHaveBeenCalledTimes(1)
    })
  })

  it('stays, with the reason, when the results of the run before it are left', async () => {
    await refuseQueued()
    await useRunStore.getState().clearActiveRun()

    expect(useRunStore.getState().queuedJob).not.toBeNull()
    expect(useRunStore.getState().queueStatus).toBe('failed: FAKE: refused')
  })

  it('is kept as well when the backend does not end the run before it', async () => {
    app.GetRunStatus.mockResolvedValue({ state: 'running' })
    queuedPUR.start()
    await vi.advanceTimersByTimeAsync(10_000)
    app.GetRunStatus.mockResolvedValue({ state: 'idle' })

    expect(app.StartBulkRunWithOptions).not.toHaveBeenCalled()
    expect(useRunStore.getState().queuedJob).not.toBeNull()
    expect(useRunStore.getState().queueStatus).toBe('failed: run still active after retries')
  })

  // Otherwise the same jobs could be created twice.
  it.each([
    ['Start Pipeline', starts[0], () => useRunStore.setState({
      queuedJob: { runType: 'pur', source: useJobStore.getState().scannedJobs } as unknown as QueuedJob,
    })],
    ['Submit Job', starts[1], () => useSingleJobStore.getState().queueJob()],
  ] as const)('is gone once %s has started the same jobs from their tab', async (_, fromTab, queue) => {
    fromTab.call.mockRejectedValueOnce('FAKE: refused')
    fromTab.start()
    await vi.advanceTimersByTimeAsync(0)
    queue()
    await vi.advanceTimersByTimeAsync(0)
    expect(useRunStore.getState().queuedJob).not.toBeNull()
    useRunStore.getState().startQueuedAgain()
    fromTab.again()
    await vi.advanceTimersByTimeAsync(10_000)

    expect(fromTab.call).toHaveBeenCalledTimes(2)
    expect(useRunStore.getState()).toMatchObject({ queuedJob: null, queueStatus: null })
  })

  it.each([
    { directory: '/scratch/b' },
    { inputMode: 'localFiles', directory: '', localFiles: ['/scratch/b.dat'] },
    { inputMode: 'remoteFiles', directory: '', remoteFileIds: ['FAKE-1'] },
  ] as const)('stays when Submit Job starts its job with other inputs: %j', async (inputs) => {
    useSingleJobStore.setState({ job, inputMode: 'directory', directory: '/scratch/a' })
    useSingleJobStore.getState().queueJob()
    await vi.advanceTimersByTimeAsync(0)
    useRunStore.setState({ queueStatus: 'failed: FAKE: refused' })
    useSingleJobStore.setState(inputs as Partial<ReturnType<typeof useSingleJobStore.getState>>)
    await useSingleJobStore.getState().submitJob()

    expect(app.StartSingleJob).toHaveBeenCalledTimes(1)
    expect(useRunStore.getState()).toMatchObject({
      queuedJob: { input: { directory: '/scratch/a' } }, queueStatus: 'failed: FAKE: refused',
    })
  })
})
