import { Link, useLocation, useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import { btn, btnSize } from '../../components/buttons'

// Previous/Next navigation (#2548, book side), entirely client-side:
// BooksPage, AuthorDetailPage's own book list, and WantedPage already have
// their current page loaded and ordered, so each hands it over as router
// `state` instead of this page re-fetching it. Not shared as an exported type
// — each list page builds the same shape independently.
interface BookNavState {
  ids: number[]
  index: number
  // How many consecutive book-detail pages deep this hop is from the
  // originating list page — 1 on the first hop in from a list, +1 on every
  // further Previous/Next. Back uses it to jump back over the WHOLE chain in
  // one step (navigate(-hopDepth)) instead of landing one book short after a
  // few hops. Not a hard-coded destination (e.g. always "/") because a book
  // can be reached from five different lists, so there's no single canonical
  // one to jump to instead — counting hops and walking back that many history
  // entries works regardless of where the chain started.
  hopDepth: number
}

export default function BookNavRow({ bookId }: { bookId: number }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const location = useLocation()

  // Validated against bookId: stale state (browser back/forward) or no state
  // at all (opened from somewhere that never set it) must read as "no nav
  // info", not point at the wrong neighbour. hopDepth normalizes to 1 rather
  // than invalidating the whole state if a producer ever omits it.
  const navState = (() => {
    const s = location.state as Partial<BookNavState> | null
    if (s && Array.isArray(s.ids) && typeof s.index === 'number' && s.ids[s.index] === bookId) {
      const hopDepth = typeof s.hopDepth === 'number' && s.hopDepth > 0 ? s.hopDepth : 1
      return { ids: s.ids, index: s.index, hopDepth }
    }
    return null
  })()
  const prevId = navState && navState.index > 0 ? navState.ids[navState.index - 1] : null
  const nextId = navState && navState.index < navState.ids.length - 1 ? navState.ids[navState.index + 1] : null
  // Back skips the entire Previous/Next chain in one jump rather than landing
  // one book short — see the hopDepth comment on BookNavState above.
  const backSteps = navState ? navState.hopDepth : 1
  // Both Prev/Next Links below carry the same ids and incremented hopDepth,
  // only the index differs — built once rather than duplicating the object
  // at each Link.
  const navStateFor = (index: number): BookNavState | undefined =>
    navState ? { ids: navState.ids, index, hopDepth: navState.hopDepth + 1 } : undefined

  // Depends only on navState/backSteps, not on `book`, so it renders the same
  // above the page's loading and not-found returns as it does in the loaded
  // page — otherwise every hop blanked the header while the next book
  // loaded, and a book deleted since the list loaded stranded the visitor on
  // "Book not found" with no Back or Previous to get out with. (Focus itself
  // lands on <body> on every hop either way, since key={id} on the outer
  // component remounts this whole subtree regardless of where this row sits
  // within it — not something this change affects.)
  return (
    <div className="mb-4 flex items-center justify-between gap-3 text-sm">
      {/* No hard-coded destination — a book can be reached from five
          different lists (Books, an author's own book list, Wanted, a
          series, a direct link), so there is no single canonical "the
          list" to name. Instead this walks back exactly as many history
          entries as the Previous/Next chain is deep (backSteps), landing
          on whichever list actually started it rather than one book
          short. */}
      <button
        onClick={() => navigate(-backSteps)}
        className="text-accent-text hover:underline"
      >
        {t('bookDetail.back')}
      </button>
      {navState && (prevId !== null || nextId !== null) && (
        <div className="flex items-center gap-2">
          {prevId !== null && (
            <Link
              to={`/book/${prevId}`}
              state={navStateFor(navState.index - 1)}
              aria-label={t('bookDetail.nav.previousAriaLabel', 'Previous book')}
              className={`${btn.ghost} ${btnSize.sm}`}
            >
              {t('bookDetail.nav.previous', '‹ Previous')}
            </Link>
          )}
          {nextId !== null && (
            <Link
              to={`/book/${nextId}`}
              state={navStateFor(navState.index + 1)}
              aria-label={t('bookDetail.nav.nextAriaLabel', 'Next book')}
              className={`${btn.ghost} ${btnSize.sm}`}
            >
              {t('bookDetail.nav.next', 'Next ›')}
            </Link>
          )}
        </div>
      )}
    </div>
  )
}
