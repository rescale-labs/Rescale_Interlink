import { expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import App from './App'
import { useRunStore } from './stores'

// The tabs have tests of their own.
vi.mock('./components/tabs', () => Object.fromEntries(
  ['SetupTab', 'SingleJobTab', 'PURTab', 'JobStatusTab', 'FileBrowserTab', 'TransfersTab', 'ActivityTab'].map((tab) => [tab, () => null])))

it('the status bar says that a cancelled run is still stopping, not that the app is ready', () => {
  render(<App />)
  expect(screen.getByText('Ready')).toBeInTheDocument()

  act(() => {
    useRunStore.getState().registerRun('run_1', 'pur', 1, [])
    useRunStore.setState((s) => ({ activeRun: { ...s.activeRun!, status: 'cancelled' } }))
  })
  expect(screen.getByText('Stopping the cancelled run...')).toBeInTheDocument()
  expect(screen.queryByText('Ready')).toBeNull()
})
