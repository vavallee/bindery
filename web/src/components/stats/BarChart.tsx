// A plain SVG column chart: one bar per value from a zero baseline, scaled to
// the largest value. No chart library. The viewBox stretches to the width it
// is given, so the bars fill a phone or a desktop card alike; text stays in
// HTML around it, where stretching cannot distort it. Each bar carries a
// <title> for a pointer, and the caller supplies a visually hidden table with
// the same values for screen readers, so the chart itself is aria-hidden.

export interface BarDatum {
  key: string
  value: number
  // The bar's tooltip, e.g. "Nov 2026: 12 books".
  title: string
}

const BAR_WIDTH = 10
const GAP = 2
const HEIGHT = 100

export default function BarChart({ data, className = '' }: { data: BarDatum[]; className?: string }) {
  const max = Math.max(0, ...data.map(d => d.value))
  const width = Math.max(1, data.length * (BAR_WIDTH + GAP) - GAP)
  return (
    <svg
      viewBox={`0 0 ${width} ${HEIGHT}`}
      preserveAspectRatio="none"
      aria-hidden="true"
      focusable="false"
      className={`block w-full h-32 ${className}`}
      data-testid="bar-chart"
    >
      {data.map((d, i) => {
        // A month with books gets at least a sliver, so it never reads as zero.
        const h = max > 0 && d.value > 0 ? Math.max((d.value / max) * HEIGHT, 2) : 0
        return (
          <rect
            key={d.key}
            x={i * (BAR_WIDTH + GAP)}
            y={HEIGHT - h}
            width={BAR_WIDTH}
            height={h}
            className="fill-accent-fill"
            data-value={d.value}
          >
            <title>{d.title}</title>
          </rect>
        )
      })}
      <line x1={0} x2={width} y1={HEIGHT} y2={HEIGHT} className="stroke-slate-400 dark:stroke-zinc-600" strokeWidth={1} vectorEffect="non-scaling-stroke" />
    </svg>
  )
}
