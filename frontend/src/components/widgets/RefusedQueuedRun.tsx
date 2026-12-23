import { useRunStore } from '../../stores/runStore'

// A queued run that was refused when its turn came. It belongs to no step any
// more, since its tab may be preparing another run by then, so it is shown above
// the steps of both job tabs, with its jobs kept until the user decides.
export function RefusedQueuedRun() {
  const queuedJob = useRunStore((s) => s.queuedJob)
  const queueStatus = useRunStore((s) => s.queueStatus)
  const startQueuedAgain = useRunStore((s) => s.startQueuedAgain)
  const dropQueued = useRunStore((s) => s.dropQueued)

  if (!queuedJob || !queueStatus?.startsWith('failed')) return null

  const jobs = queuedJob.runType === 'single' ? [queuedJob.input.job] : queuedJob.input.jobs
  return (
    <div className="flex items-center gap-3 px-6 py-3 border-b border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-900/20 text-sm text-red-700 dark:text-red-400">
      <div className="flex-1 min-w-0 break-words">
        <p>Queue failed: {queueStatus.replace('failed: ', '')}</p>
        <p>{jobs.length === 1 ? `The queued job "${jobs[0].jobName}" is kept.` : `The ${jobs.length} queued jobs are kept.`}</p>
      </div>
      <button
        onClick={startQueuedAgain}
        className="flex-shrink-0 px-3 py-1.5 bg-blue-500 text-white rounded hover:bg-blue-600"
      >
        Start Again
      </button>
      <button
        onClick={dropQueued}
        className="flex-shrink-0 px-3 py-1.5 border border-red-300 dark:border-red-700 rounded hover:bg-red-100 dark:hover:bg-red-900/40"
      >
        Discard
      </button>
    </div>
  )
}
