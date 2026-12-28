import { describe, it, expect } from 'vitest'
import { http, HttpResponse } from 'msw'
import { request, uploadFile } from './core'
import { draftsLocked, unlockDrafts } from '../util/draftStorage'
import { apiUrl, server } from '../test/msw'

describe('401 handling and form drafts (#4737)', () => {
  it('wipes drafts when a request comes back 401', async () => {
    sessionStorage.setItem('bindery.draft.downloadClient.add', '{"v":1}')
    server.use(http.get(apiUrl('/anything'), () => new HttpResponse(null, { status: 401 })))
    await expect(request('/anything')).rejects.toThrow()
    expect(sessionStorage.getItem('bindery.draft.downloadClient.add')).toBeNull()
  })

  it('wipes and locks drafts when an upload comes back 401', async () => {
    unlockDrafts('user:admin')
    sessionStorage.setItem('bindery.draft.downloadClient.add', '{"v":2}')
    server.use(http.post(apiUrl('/upload'), () => new HttpResponse(null, { status: 401 })))
    await expect(uploadFile('/upload', new FormData())).rejects.toThrow()
    expect(sessionStorage.getItem('bindery.draft.downloadClient.add')).toBeNull()
    expect(draftsLocked()).toBe(true)
  })
})
