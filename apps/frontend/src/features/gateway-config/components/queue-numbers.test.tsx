import { afterEach, expect, it, vi } from 'vitest'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { QueueNumbers } from './queue-numbers'
import { fetchJson } from '@/lib/http-client'

vi.mock('@/lib/http-client', () => ({
  resolveGatewayApiBaseUrl: () => '/api',
  HttpError: Error,
  fetchJson: vi.fn(),
}))
afterEach(() => {
  cleanup()
  vi.resetAllMocks()
})
const saved = {
  revision: 5,
  rules: [
    { number: '14131', mode: 'continuous' },
    { number: '001', mode: 'continuous' },
    { number: '144', mode: 'single' },
  ],
}
async function show() {
  render(<QueueNumbers />)
  fireEvent.click(screen.getByRole('button', { name: 'Queue numbers' }))
  return screen.findByLabelText('Continuous video')
}
it('validates exact numbers across both modes and saves multiple entries', async () => {
  const api = vi.mocked(fetchJson)
  api
    .mockResolvedValueOnce({ revision: 4, rules: [] })
    .mockResolvedValueOnce(saved)
  const input = await show()
  const button = screen.getByRole('button', { name: 'Save changes' })
  fireEvent.change(input, { target: { value: '14131, 001*' } })
  expect(screen.getByRole('alert').textContent).toMatch(/digits/)
  fireEvent.change(input, { target: { value: '14131\n001' } })
  const other = screen.getByLabelText('Single short clip')
  fireEvent.change(other, { target: { value: '001' } })
  expect(screen.getByRole('alert').textContent).toMatch(/Duplicate/)
  fireEvent.click(button)
  expect(api).toHaveBeenCalledTimes(1)
  fireEvent.change(other, { target: { value: '144' } })
  fireEvent.click(button)
  await screen.findByText(/Saved/)
  expect(api).toHaveBeenLastCalledWith(
    '/api/config/queue-numbers',
    expect.objectContaining({
      method: 'PUT',
      body: JSON.stringify({ ...saved, revision: 4 }),
    }),
  )
})
it('can disable all numbers and does not overwrite a conflicting edit', async () => {
  const api = vi.mocked(fetchJson)
  api
    .mockResolvedValueOnce(saved)
    .mockRejectedValueOnce(Object.assign(new Error(), { status: 409 }))
    .mockResolvedValueOnce({ revision: 6, rules: [] })
  const input = await show()
  expect((input as HTMLTextAreaElement).value).toBe('14131, 001')
  for (const field of [input, screen.getByLabelText('Single short clip')])
    fireEvent.change(field, { target: { value: '' } })
  const button = screen.getByRole('button', { name: 'Save changes' })
  fireEvent.click(button)
  await screen.findByText(/Another admin/)
  expect(api).toHaveBeenLastCalledWith(
    '/api/config/queue-numbers',
    expect.objectContaining({
      body: JSON.stringify({ revision: 5, rules: [] }),
    }),
  )
  fireEvent.click(button)
  expect(api).toHaveBeenCalledTimes(2)
  fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
})
