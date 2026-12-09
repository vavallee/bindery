import { describe, expect, it } from 'vitest'
import { userLabel, userNames } from './userNames'
import type { ManagedUser } from '../api/client'

const user = (extra: Partial<ManagedUser>): ManagedUser => ({
  id: 1, username: '100200300', role: 'user', createdAt: '2026-01-01T00:00:00Z', autoApproveRequests: false, ...extra,
})

describe('userNames', () => {
  it('strips control and bidi characters and trims the display name', () => {
    const u = user({ displayName: '  \u202EJane\n\u2066 Doe\u200F\u0007  ' })
    expect(userNames(u).primary).toBe('Jane Doe')
    expect(userLabel(u)).toBe('Jane Doe (100200300)')
  })

  it('falls back to the username when the display name is blank once cleaned', () => {
    expect(userLabel(user({ displayName: ' \t\u202E ' }))).toBe('100200300')
  })
})
