import { describe, it, expect } from 'vitest'
import { http, HttpResponse } from 'msw'
import { request } from './core'
import { apiUrl, server } from '../test/msw'

describe('401 handling and form drafts (#4737)', () => {
  it('wipes drafts when a request comes back 401', async () => {
    sessionStorage.setItem('bindery.draft.downloadClient.add', '{"v":1}')
    server.use(http.get(apiUrl('/anything'), () => new HttpResponse(null, { status: 401 })))
    await expect(request('/anything')).rejects.toThrow()
    expect(sessionStorage.getItem('bindery.draft.downloadClient.add')).toBeNull()
  })
})
