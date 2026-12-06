import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import BarChart from './BarChart'
import ProgressBar from './ProgressBar'

describe('ProgressBar', () => {
  it('exposes its value to assistive tech', () => {
    render(<ProgressBar value={3} max={8} label="Discworld: 3 of 8 books" />)
    const bar = screen.getByRole('progressbar', { name: 'Discworld: 3 of 8 books' })
    expect(bar).toHaveAttribute('aria-valuemin', '0')
    expect(bar).toHaveAttribute('aria-valuemax', '8')
    expect(bar).toHaveAttribute('aria-valuenow', '3')
    expect((bar.firstChild as HTMLElement).style.width).toBe('37.5%')
  })

  it('clamps a value past the maximum and survives a zero maximum', () => {
    const { rerender } = render(<ProgressBar value={12} max={8} label="over" />)
    expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '8')
    rerender(<ProgressBar value={0} max={0} label="empty" />)
    expect((screen.getByRole('progressbar').firstChild as HTMLElement).style.width).toBe('0%')
  })
})

describe('BarChart', () => {
  const data = [
    { key: '2026-09', value: 0, title: 'Sep 2026: 0 books' },
    { key: '2026-10', value: 5, title: 'Oct 2026: 5 books' },
    { key: '2026-11', value: 10, title: 'Nov 2026: 10 books' },
  ]

  it('draws one titled bar per value from a zero baseline', () => {
    render(<BarChart data={data} />)
    const svg = screen.getByTestId('bar-chart')
    expect(svg).toHaveAttribute('aria-hidden', 'true')
    const rects = Array.from(svg.querySelectorAll('rect'))
    expect(rects.map(r => r.querySelector('title')?.textContent)).toEqual(data.map(d => d.title))
    // Heights scale to the largest value; every bar's foot is the baseline.
    expect(rects.map(r => Number(r.getAttribute('height')))).toEqual([0, 50, 100])
    for (const r of rects) {
      expect(Number(r.getAttribute('y')) + Number(r.getAttribute('height'))).toBe(100)
    }
    expect(svg.querySelector('line')).toHaveAttribute('y1', '100')
  })

  it('renders an all zero series without dividing by zero', () => {
    render(<BarChart data={data.map(d => ({ ...d, value: 0 }))} />)
    const heights = Array.from(screen.getByTestId('bar-chart').querySelectorAll('rect')).map(r => r.getAttribute('height'))
    expect(heights).toEqual(['0', '0', '0'])
  })
})
