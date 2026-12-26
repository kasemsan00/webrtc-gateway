import { useState } from 'react'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  DatePicker,
  DateRangePicker,
  formatDateRangeLabel,
  formatDateValue,
  parseDateValue,
} from './date-picker'

afterEach(() => {
  cleanup()
})

describe('DatePicker helpers', () => {
  it('parses valid YYYY-MM-DD strings without timezone shift', () => {
    const parsed = parseDateValue('2026-11-20')
    expect(parsed).toBeInstanceOf(Date)
    expect(parsed?.getFullYear()).toBe(2026)
    expect(parsed?.getMonth()).toBe(10)
    expect(parsed?.getDate()).toBe(20)
    expect(formatDateValue(parsed!)).toBe('2026-11-20')
  })

  it('rejects empty and impossible calendar dates', () => {
    expect(parseDateValue('')).toBeUndefined()
    expect(parseDateValue(undefined)).toBeUndefined()
    expect(parseDateValue('2026-02-31')).toBeUndefined()
    expect(parseDateValue('not-a-date')).toBeUndefined()
  })
})

describe('DatePicker component', () => {
  it('renders formatted value and calls onChange with YYYY-MM-DD when a day is picked', () => {
    const onChange = vi.fn()
    render(
      <DatePicker
        value="2026-11-20"
        onChange={onChange}
        aria-label="Anchor date"
      />,
    )

    const trigger = screen.getByRole('button', { name: 'Anchor date' })
    expect(trigger.textContent).toContain('20 Nov 2026')

    fireEvent.click(trigger)
    const day15 = screen.getByRole('button', { name: /November 15/i })
    fireEvent.click(day15)

    expect(onChange).toHaveBeenCalledWith('2026-11-15')
  })

  it('supports clearing when clearable is enabled', () => {
    const onChange = vi.fn()
    render(
      <DatePicker
        value="2026-11-20"
        onChange={onChange}
        clearable
        placeholder="From date"
        aria-label="From date"
      />,
    )

    fireEvent.click(screen.getByRole('button', { name: 'From date' }))
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))

    expect(onChange).toHaveBeenCalledWith('')
  })

  it('shows placeholder when empty', () => {
    render(
      <DatePicker
        value=""
        onChange={vi.fn()}
        placeholder="Select date"
        aria-label="Empty date"
      />,
    )

    const trigger = screen.getByRole('button', { name: 'Empty date' })
    expect(trigger.textContent).toContain('Select date')
    expect(trigger.getAttribute('data-empty')).toBe('true')
  })
})

describe('DateRangePicker helpers', () => {
  it('formats full, single-day, and open-ended ranges', () => {
    const nov10 = parseDateValue('2026-11-10')
    const nov15 = parseDateValue('2026-11-15')
    expect(formatDateRangeLabel(nov10, nov15)).toBe('10 Nov 2026 – 15 Nov 2026')
    expect(formatDateRangeLabel(nov10, nov10)).toBe('10 Nov 2026')
    expect(formatDateRangeLabel(nov10, undefined)).toBe('10 Nov 2026 – …')
    expect(formatDateRangeLabel(undefined, nov15)).toBe('… – 15 Nov 2026')
    expect(formatDateRangeLabel(undefined, undefined)).toBeUndefined()
  })
})

describe('DateRangePicker component', () => {
  it('selects a start and end date range, keeping popover open until end date is picked', () => {
    const onChange = vi.fn()

    function Harness() {
      const [range, setRange] = useState<{ from?: string; to?: string }>({
        from: '2026-11-01',
        to: '2026-11-05',
      })
      return (
        <DateRangePicker
          from={range.from}
          to={range.to}
          onChange={(next) => {
            onChange(next)
            setRange(next)
          }}
          clearable
          aria-label="Date range"
        />
      )
    }

    render(<Harness />)

    const trigger = screen.getByRole('button', { name: 'Date range' })
    expect(trigger.textContent).toContain('01 Nov 2026 – 05 Nov 2026')

    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('button', { name: /November 10/i }))
    expect(onChange).toHaveBeenLastCalledWith({
      from: '2026-11-10',
      to: undefined,
    })
    expect(screen.getByText('Select end date')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: /November 15/i }))
    expect(onChange).toHaveBeenLastCalledWith({
      from: '2026-11-10',
      to: '2026-11-15',
    })
    expect(trigger.textContent).toContain('10 Nov 2026 – 15 Nov 2026')
  })

  it('clears the selected range when Clear is clicked', () => {
    const onChange = vi.fn()
    render(
      <DateRangePicker
        from="2026-11-10"
        to="2026-11-15"
        onChange={onChange}
        clearable
        aria-label="Date range"
      />,
    )

    fireEvent.click(screen.getByRole('button', { name: 'Date range' }))
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))

    expect(onChange).toHaveBeenCalledWith({ from: undefined, to: undefined })
  })

  it('shows placeholder when empty', () => {
    render(
      <DateRangePicker
        onChange={vi.fn()}
        placeholder="Date range"
        aria-label="Date range"
      />,
    )

    const trigger = screen.getByRole('button', { name: 'Date range' })
    expect(trigger.textContent).toContain('Date range')
    expect(trigger.getAttribute('data-empty')).toBe('true')
  })
})
