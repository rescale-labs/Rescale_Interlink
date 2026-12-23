// Job domain types shared by the stores, the tabs and the widgets. They live
// apart from the stores so that using them does not import a store.

import type { wailsapp } from '../../wailsjs/go/models'
import type { LogLevel } from './events'

// Steps of the PUR tab's workflow
export type WorkflowState =
  | 'initial'
  | 'pathChosen'
  | 'templateReady'
  | 'directoriesScanned'
  | 'jobsValidated'
  | 'executing'
  | 'completed'
  | 'error'

// Workflow path enum. 'createSweep' is the dedicated DOE parameter-sweep entry:
// like 'createNew' it builds a base job, but the base job is expanded into one
// case per design point rather than scanned from directories.
export type WorkflowPath = 'unknown' | 'loadCSV' | 'createNew' | 'createSweep'

// Job spec from Go. Derived from the generated binding rather than restated:
// a hand-written copy silently drops any field the Go DTO gains, which is how
// tarSubpath and inputFiles went missing from the CSV round-trip.
export type JobSpec = wailsapp.JobSpecDTO

// Job row for the jobs table
export interface JobRow {
  index: number
  directory: string
  jobName: string
  tarStatus: string
  uploadStatus: string
  uploadProgress: number
  createStatus: string
  submitStatus: string
  status: string
  jobId: string
  error: string
}

// Pipeline log entry for in-tab display
export interface PipelineLogEntry {
  timestamp: number
  level: LogLevel
  message: string
  jobName?: string
}

// Per-stage stats for pipeline summary
export interface PipelineStageStats {
  tar: { completed: number; failed: number }
  upload: { completed: number; failed: number }
  create: { completed: number; failed: number }
  submit: { completed: number; failed: number }
}
