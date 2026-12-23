import { isStopping, useRunStore } from '../../stores/runStore'

// Shown by both job tabs, whatever their page, from a cancel until the run has
// ended, which can take long: archiving a folder cannot be interrupted.
export function StoppingRunBar() {
  if (!useRunStore(isStopping)) return null
  return (
    <p className="px-6 py-3 border-b text-sm border-blue-200 dark:border-blue-800 bg-blue-50 dark:bg-blue-900/20 text-blue-700 dark:text-blue-400">
      The cancelled run is still stopping: a folder that is being archived is finished first.
      Its counts are final, and a new run can start, when this line goes.
    </p>
  )
}
