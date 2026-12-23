// Run session persistence and monitoring types.

import type { JobRow, PipelineStageStats, PipelineLogEntry } from './jobs'
import type { wailsapp } from '../../wailsjs/go/models'

export type RunType = 'pur' | 'single'
// 'unconfirmed': the run is over and nothing failed, but the platform never
// confirmed one or more job creations. It is terminal, and it is not a success.
export type RunState = 'active' | 'completed' | 'failed' | 'cancelled' | 'interrupted' | 'unconfirmed'

export function isTerminalRunState(status: RunState): boolean {
  return status === 'completed' || status === 'failed' || status === 'cancelled' || status === 'unconfirmed'
}

export interface ActiveRun {
  runId: string
  runType: RunType
  startTime: number          // Date.now()
  status: RunState
  totalJobs: number
  completedJobs: number
  failedJobs: number
  unconfirmedJobs: number    // Creations the platform never confirmed
  durationMs: number
  jobRows: JobRow[]
  pipelineStageStats: PipelineStageStats
  pipelineLogs: PipelineLogEntry[]
}

export interface CompletedRun {
  runId: string
  runType: RunType
  startTime: number
  totalJobs: number
  completedJobs: number
  failedJobs: number
  unconfirmedJobs: number
  durationMs: number
  jobRows: JobRow[]          // Snapshot at completion
  finalStatus: 'completed' | 'failed' | 'cancelled' | 'interrupted' | 'unconfirmed'
}

// Discriminated union for type-safe queue. Inputs are deep-copied at queue time
// to prevent mutation from subsequent UI edits.
// source is the job or job list on the tab it was queued from, never read, only
// compared: starting that from its tab is starting this run.
export type QueuedJob =
  | { runType: 'single'; source: wailsapp.JobSpecDTO; input: wailsapp.SingleJobInputDTO }
  | { runType: 'pur'; source: wailsapp.JobSpecDTO[]; input: { jobs: wailsapp.JobSpecDTO[]; opts: wailsapp.PURRunOptionsDTO } }

// Minimal info persisted to localStorage for restart recovery
export interface PersistedActiveRun {
  runId: string
  runType: RunType
  startTime: number
  totalJobs: number
}
