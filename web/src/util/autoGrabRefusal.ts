import type { BulkResult } from '../api/bulk'

/**
 * Reason code the bulk endpoints return per ID when a user initiated search
 * was refused because the global "Enable automatic grabbing" switch is off.
 *
 * Before #2669 those handlers answered ok:true and the search was dropped in a
 * background goroutine, so the button flashed and nothing happened. Matching on
 * the code rather than on the server's English text keeps the message
 * translatable and lets the UI point at the setting.
 */
export const AUTO_GRAB_DISABLED_CODE = 'auto_grab_disabled'

/**
 * Reason code for a user initiated search refused because no download client
 * is enabled (#4656). Without one every indexer was asked and the results were
 * then dropped, while the response said the search had started.
 */
export const NO_DOWNLOAD_CLIENT_CODE = 'no_download_client'

/**
 * The localised message for a bulk search the server refused up front, or
 * null when nothing was refused. Both causes are global, so in practice it is
 * every search entry or none, but one refused entry is already enough to tell
 * the user nothing ran. The auto grab switch wins when both apply,
 * matching the server, which reports that one. singleBook picks the wording
 * for the book page's Automatic search, which sits next to the interactive
 * Search button: the bulk wording tells the reader to open a single book,
 * which is where they already are.
 */
export function searchRefusalMessage(
  res: BulkResult | null | undefined,
  t: (key: string) => string,
  singleBook = false,
): string | null {
  if (!res?.results) return null
  const codes = new Set(Object.values(res.results).map(r => r?.code))
  if (codes.has(AUTO_GRAB_DISABLED_CODE)) {
    return singleBook ? t('search.autoGrabDisabledSingleBook') : t('search.autoGrabDisabled')
  }
  if (codes.has(NO_DOWNLOAD_CLIENT_CODE)) {
    return singleBook ? t('search.noDownloadClientSingleBook') : t('search.noDownloadClient')
  }
  return null
}
