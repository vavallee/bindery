import { describe, expect, it } from 'vitest'
import { searchRefusalMessage } from './autoGrabRefusal'

const t = (key: string) => `t:${key}`
const res = (...codes: (string | undefined)[]) => ({
  results: Object.fromEntries(codes.map((code, i) => [String(i + 1), { ok: code === undefined, code }])),
})

describe('searchRefusalMessage', () => {
  it('is null when nothing was refused', () => {
    expect(searchRefusalMessage(res(undefined, undefined), t)).toBeNull()
    expect(searchRefusalMessage(null, t)).toBeNull()
    expect(searchRefusalMessage({ results: { '1': { ok: false, code: 'has_files' } } }, t)).toBeNull()
  })

  it('names the auto grab switch, in the bulk or single book wording', () => {
    expect(searchRefusalMessage(res('auto_grab_disabled'), t)).toBe('t:search.autoGrabDisabled')
    expect(searchRefusalMessage(res('auto_grab_disabled'), t, true)).toBe('t:search.autoGrabDisabledSingleBook')
  })

  // #4656
  it('names the missing download client, in the bulk or single book wording', () => {
    expect(searchRefusalMessage(res('no_download_client', 'no_download_client'), t)).toBe('t:search.noDownloadClient')
    expect(searchRefusalMessage(res('no_download_client'), t, true)).toBe('t:search.noDownloadClientSingleBook')
  })

  it('reports the auto grab switch when both codes appear, as the server does', () => {
    expect(searchRefusalMessage(res('no_download_client', 'auto_grab_disabled'), t)).toBe('t:search.autoGrabDisabled')
  })
})
