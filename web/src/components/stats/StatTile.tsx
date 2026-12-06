import type { ReactNode } from 'react'
import { Link } from 'react-router'

// One headline figure on the Dashboard: a label, the number as text, an
// optional line under it, and a link to the list the number counts, so the
// figure is always one click from the books behind it.
export default function StatTile({ label, value, detail, to }: {
  label: string
  value: number
  detail?: ReactNode
  to: string
}) {
  return (
    <Link
      to={to}
      className="block p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 hover:border-accent-ring transition-colors"
    >
      <span className="block text-sm text-fg-muted">{label}</span>
      <span className="block text-3xl font-bold tabular-nums mt-1">{value.toLocaleString()}</span>
      {detail && <span className="block text-xs text-fg-muted mt-1">{detail}</span>}
    </Link>
  )
}
