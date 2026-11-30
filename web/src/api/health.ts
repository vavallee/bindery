import { request } from './core'

// GET /system/health: the Dashboard's health list, admin only. See
// docs/API.md, "System health". Only failing checks are listed; the rest are
// counted in passing.
export type HealthSource = 'indexer' | 'downloadClient' | 'queue' | 'rootFolder' | 'scheduler'
export type HealthSeverity = 'warning' | 'error'

export interface HealthCheck {
  source: HealthSource
  // Stable and translatable, e.g. "indexer.failing".
  code: string
  severity: HealthSeverity
  // English fallbacks for a code this build has no string for.
  message: string
  fix: string
  // An in app path, e.g. "/settings?tab=indexers".
  link: string
  params?: Record<string, string>
}

export interface SystemHealth {
  checks: HealthCheck[]
  passing: number
  total: number
}

export const healthApi = {
  systemHealth: () => request<SystemHealth>('/system/health'),
}
