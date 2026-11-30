// A horizontal progress bar with the accessible progressbar role. The value is
// never carried by the bar alone: callers print it as text beside it, and
// aria-label names what it measures for a screen reader.
export default function ProgressBar({ value, max, label, className = '' }: {
  value: number
  max: number
  label: string
  className?: string
}) {
  const safeMax = Math.max(max, 0)
  const clamped = Math.min(Math.max(value, 0), safeMax)
  const pct = safeMax > 0 ? (clamped / safeMax) * 100 : 0
  return (
    <div
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={safeMax}
      aria-valuenow={clamped}
      aria-label={label}
      className={`h-2 w-full rounded-full bg-slate-200 dark:bg-zinc-800 overflow-hidden ${className}`}
    >
      <div className="h-full rounded-full bg-accent-fill" style={{ width: `${pct}%` }} />
    </div>
  )
}
