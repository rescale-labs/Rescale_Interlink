// SingleJob state store — extracts local state from SingleJobTab.tsx
// so it persists across tab navigation.

import { create } from 'zustand'
import * as App from '../../wailsjs/go/wailsapp/App'
import { wailsapp } from '../../wailsjs/go/models'
import type { JobSpec, JobRow } from '../types/jobs'
import { makePendingJobRow } from '../utils/jobs'
import { useConfigStore } from './configStore'
import { DEFAULT_JOB_TEMPLATE } from './jobStore'

// Single job workflow states
type SingleJobState =
  | 'initial'
  | 'jobConfigured'
  | 'inputsReady'
  | 'executing'
  | 'completed'
  | 'failed'

// Input mode for single job
type InputMode = 'directory' | 'localFiles' | 'remoteFiles'

// File info for displaying sizes
export interface FileInfo {
  path: string
  name: string
  isDir: boolean
  size: number
  fileCount: number
}

interface SingleJobStore {
  state: SingleJobState
  job: JobSpec
  inputMode: InputMode
  directory: string
  localFiles: string[]
  remoteFileIds: string[]
  error: string | null
  startError: string | null // Why the submit step did not start the job; gone once the step is left
  runId: string | null // The run of the last submit, from its start on
  fileInfoMap: Record<string, FileInfo>

  // UI state
  showTemplateBuilder: boolean
  showLoadMenu: boolean
  showSaveMenu: boolean
  showRemoteFilePicker: boolean

  // Actions
  setState: (s: SingleJobState) => void
  setJob: (j: JobSpec) => void
  setInputMode: (m: InputMode) => void
  setDirectory: (d: string) => void
  addLocalFiles: (files: string[]) => void
  removeLocalFile: (idx: number) => void
  clearLocalFiles: () => void
  setRemoteFileIds: (ids: string[]) => void
  setError: (e: string | null) => void
  setFileInfoMap: (updater: (prev: Record<string, FileInfo>) => Record<string, FileInfo>) => void
  setShowTemplateBuilder: (v: boolean) => void
  setShowLoadMenu: (v: boolean) => void
  setShowSaveMenu: (v: boolean) => void
  setShowRemoteFilePicker: (v: boolean) => void

  isInputsValid: () => boolean

  submitJob: () => Promise<string | null>
  queueJob: () => void
  reset: () => void
}

export const useSingleJobStore = create<SingleJobStore>((set, get) => ({
  state: 'initial',
  job: { ...DEFAULT_JOB_TEMPLATE },
  inputMode: 'directory',
  directory: '',
  localFiles: [],
  remoteFileIds: [],
  error: null,
  startError: null,
  runId: null,
  fileInfoMap: {},

  showTemplateBuilder: false,
  showLoadMenu: false,
  showSaveMenu: false,
  showRemoteFilePicker: false,

  setState: (s) => set({ state: s, startError: null }),
  setJob: (j) => set({ job: j }),
  setInputMode: (m) => set({
    inputMode: m,
    directory: '',
    localFiles: [],
    remoteFileIds: [],
    fileInfoMap: {},
  }),
  setDirectory: (d) => set({ directory: d }),
  addLocalFiles: (files) => set((prev) => {
    const existing = new Set(prev.localFiles)
    const newFiles = files.filter((f) => !existing.has(f))
    return { localFiles: [...prev.localFiles, ...newFiles] }
  }),
  removeLocalFile: (idx) => set((prev) => {
    const pathToRemove = prev.localFiles[idx]
    const updated = prev.localFiles.filter((_, i) => i !== idx)
    if (pathToRemove) {
      const { [pathToRemove]: _, ...rest } = prev.fileInfoMap
      return { localFiles: updated, fileInfoMap: rest }
    }
    return { localFiles: updated }
  }),
  clearLocalFiles: () => set({ localFiles: [], fileInfoMap: {} }),
  setRemoteFileIds: (ids) => set({ remoteFileIds: ids }),
  setError: (e) => set({ error: e }),
  setFileInfoMap: (updater) => set((prev) => ({
    fileInfoMap: updater(prev.fileInfoMap),
  })),
  setShowTemplateBuilder: (v) => set({ showTemplateBuilder: v }),
  setShowLoadMenu: (v) => set({ showLoadMenu: v }),
  setShowSaveMenu: (v) => set({ showSaveMenu: v }),
  setShowRemoteFilePicker: (v) => set({ showRemoteFilePicker: v }),

  isInputsValid: () => {
    const { inputMode, directory, localFiles, remoteFileIds } = get()
    switch (inputMode) {
      case 'directory':
        return !!directory
      case 'localFiles':
        return localFiles.length > 0
      case 'remoteFiles':
        return remoteFileIds.length > 0
      default:
        return false
    }
  },

  submitJob: async () => {
    const { job, inputMode, directory, localFiles, remoteFileIds, isInputsValid, runId: lastRunId } = get()
    if (!isInputsValid()) return null

    set({ error: null, startError: null, runId: null, state: 'executing' })

    const input = {
      job,
      inputMode,
      directory,
      localFiles,
      remoteFileIds,
    } as wailsapp.SingleJobInputDTO
    let runId = ''
    let refusal = await useConfigStore.getState().waitForSave()
    if (!refusal) {
      try {
        runId = await App.StartSingleJob(input)
      } catch (err) {
        refusal = (await import('./runStore')).startRefusal('job', err)
      }
    }
    if (refusal) {
      // Unless another job is being prepared by now. The review step goes on
      // saying what the try before left on the platform.
      if (get().job === job) set({ startError: refusal, state: 'inputsReady', runId: lastRunId })
      return null
    }

    try {
      if (runId) {
        // Build initial single-element jobRows
        const initialJobRows: JobRow[] = [makePendingJobRow({
          index: 0,
          directory: inputMode === 'directory' ? directory : '',
          jobName: job.jobName,
        })]

        // Register with runStore
        const { useRunStore } = await import('./runStore')
        const runStore = useRunStore.getState()
        runStore.registerRun(runId, 'single', 1, initialJobRows)
        set({ runId })
        runStore.startPolling(1000)
        // The same settings and the same inputs: the queued job is this one.
        const { queuedJob } = runStore
        if (queuedJob?.runType === 'single' && JSON.stringify(queuedJob.input) === JSON.stringify(input)) {
          runStore.dropQueued()
        }

        return runId
      }
      return null
    } catch (err) {
      set({
        error: err instanceof Error ? err.message : String(err),
        state: 'failed',
      })
      return null
    }
  },

  queueJob: () => {
    const { job, inputMode, directory, localFiles, remoteFileIds } = get()

    // Deep-copy to create an immutable snapshot (prevents mutation from subsequent UI edits)
    const inputSnapshot = structuredClone({
      job,
      inputMode,
      directory,
      localFiles,
      remoteFileIds,
    }) as wailsapp.SingleJobInputDTO

    import('./runStore').then(({ useRunStore }) => {
      const runStore = useRunStore.getState()
      runStore.setQueuedJob({
        runType: 'single',
        input: inputSnapshot,
      })
      runStore.setQueueStatus('queued')
    })
  },

  reset: () => {
    set({
      state: 'initial',
      job: { ...DEFAULT_JOB_TEMPLATE },
      inputMode: 'directory',
      directory: '',
      localFiles: [],
      remoteFileIds: [],
      error: null,
      startError: null,
      runId: null,
      fileInfoMap: {},
      showTemplateBuilder: false,
      showLoadMenu: false,
      showSaveMenu: false,
      showRemoteFilePicker: false,
    })
  },
}))
