import { afterEach, expect, it } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { PipelineLogPanel } from './PipelineLogPanel'

afterEach(cleanup)

it('colours errors and warnings, by the level names log events carry', () => {
  render(<PipelineLogPanel logs={[
    { timestamp: 0, level: 'ERROR', message: 'upload failed' },
    { timestamp: 0, level: 'WARN', message: 'upload slow' },
    { timestamp: 0, level: 'INFO', message: 'upload done' },
  ]} />)
  fireEvent.click(screen.getByRole('button', { name: /Show Pipeline Log/ }))

  expect(screen.getByText(/upload failed/)).toHaveClass('text-red-400')
  expect(screen.getByText(/upload slow/)).toHaveClass('text-yellow-400')
  expect(screen.getByText(/upload done/).className).toBe('py-0.5')
})
