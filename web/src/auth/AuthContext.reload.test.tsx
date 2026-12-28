import { describe, it, expect, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { apiUrl, server } from '../test/msw'
import { makeAuthStatus } from '../test-utils'

const KEY = 'bindery.draft.downloadClient.add'

// A proxy sign in is a full page load, so nothing in memory remembers who the
// tab belonged to before; only the stored draft names its owner (#4737).
describe('page load as another user', () => {
  it('removes the previous user\'s draft without anyone opening Settings', async () => {
    sessionStorage.setItem(KEY, JSON.stringify({ v: 2, owner: 'user:alice', type: 'sabnzbd', name: 'Draft', host: 'alice-nas.lan', port: '8080', useSSL: false, urlBase: '', category: 'books', categoryAudiobook: '', enabledForBooks: true, enabledForAudiobooks: true, priority: '0', pathRemap: '/alice:/mnt', removeOnImport: false }))
    sessionStorage.setItem('bindery.draft.other', 'x')
    server.use(
      http.get(apiUrl('/auth/status'), () => HttpResponse.json(makeAuthStatus({ authenticated: true, username: 'bob', role: 'user', mode: 'proxy' }))),
      http.get(apiUrl('/auth/csrf'), () => HttpResponse.json({ csrfToken: 't' })),
    )
    vi.resetModules()
    const { AuthProvider, useAuth } = await import('./AuthContext')
    const ds = await import('../util/draftStorage')
    expect(ds.draftOwner()).toBeNull()
    function Probe() { const { status, loading } = useAuth(); return <div data-testid="who">{loading ? 'loading' : status?.username}</div> }
    render(<AuthProvider><Probe /></AuthProvider>)
    await waitFor(() => expect(screen.getByTestId('who')).toHaveTextContent('bob'))
    expect(ds.draftOwner()).toBe('user:bob')
    expect(sessionStorage.getItem(KEY)).toBeNull()
    expect(sessionStorage.getItem('bindery.draft.other')).toBeNull()
    expect(JSON.stringify(Object.entries(sessionStorage))).not.toMatch(/alice/)
  })
})
