import clsx from 'clsx'
import { useRunStore } from '../../stores/runStore'

const BAR_COLORS = {
  queued: 'border-yellow-200 dark:border-yellow-800 bg-yellow-50 dark:bg-yellow-900/20 text-yellow-700 dark:text-yellow-400',
  starting: 'border-blue-200 dark:border-blue-800 bg-blue-50 dark:bg-blue-900/20 text-blue-700 dark:text-blue-400',
  started: 'border-green-200 dark:border-green-800 bg-green-50 dark:bg-green-900/20 text-green-700 dark:text-green-400',
  failed: 'border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-900/20 text-red-700 dark:text-red-400',
}

// The queued run, from Queue Run or Queue Job until it has started. It belongs
// to no step, since its tab may be preparing another run by then, so it is shown
// at the top of both job tabs, whatever they show. One that was refused when its turn came is
// kept with its jobs until the user decides.
export function QueuedRunBar() {
  const queuedJob = useRunStore((s) => s.queuedJob)
  const queueStatus = useRunStore((s) => s.queueStatus)
  const startQueuedAgain = useRunStore((s) => s.startQueuedAgain)
  const dropQueued = useRunStore((s) => s.dropQueued)

  const phase = queueStatus?.split(':')[0] as keyof typeof BAR_COLORS | undefined
  if (!phase || (!queuedJob && phase !== 'started')) return null

  const jobs = queuedJob?.runType === 'single' ? [queuedJob.input.job] : queuedJob?.input.jobs ?? []
  const what = jobs.length === 1 ? `queued job "${jobs[0].jobName}"` : `${jobs.length} queued jobs`
  return (
    <div className={clsx('flex items-center gap-3 px-6 py-3 border-b text-sm', BAR_COLORS[phase])}>
      <div className="flex-1 min-w-0 break-words">
        {phase === 'queued' && <p>The {what} will start when the current run ends.</p>}
        {phase === 'starting' && <p>Starting the {what}…</p>}
        {phase === 'started' && <p>The queued run has started.</p>}
        {phase === 'failed' && (
          <>
            <p>Queue failed: {queueStatus?.replace('failed: ', '')}</p>
            <p>The {what} {jobs.length === 1 ? 'is' : 'are'} kept.</p>
          </>
        )}
      </div>
      {phase === 'failed' && (
        <button
          onClick={startQueuedAgain}
          className="flex-shrink-0 px-3 py-1.5 bg-blue-500 text-white rounded hover:bg-blue-600"
        >
          Start Again
        </button>
      )}
      {(phase === 'failed' || phase === 'queued') && (
        <button
          onClick={dropQueued}
          className="flex-shrink-0 px-3 py-1.5 border border-current rounded hover:bg-white/50 dark:hover:bg-black/20"
        >
          Discard
        </button>
      )}
    </div>
  )
}
