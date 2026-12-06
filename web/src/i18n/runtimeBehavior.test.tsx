import { act, render, screen } from '@testing-library/react'
import { useTranslation } from 'react-i18next'
import { afterEach, describe, expect, it, vi } from 'vitest'
import i18n, { i18nReady } from './index'

// Runtime behaviour of the app's own i18next setup that a library major can
// change without any type error or component test noticing: plural forms,
// interpolation, fallback, language code handling and re-rendering. Added for
// the move to i18next 27 and react-i18next 18.

type Tree = { [key: string]: string | Tree }

const files = import.meta.glob<Tree>('./locales/*.json', { import: 'default', eager: true })
const bundles = Object.entries(files).map(
  ([path, tree]) => [path.replace(/^.*\/(\w+)\.json$/, '$1'), tree] as const,
)

function values(tree: Tree): string[] {
  return Object.values(tree).flatMap(v => (typeof v === 'string' ? [v] : values(v)))
}

const plural = 'addToLibrary.book.showMoreIdentifiers'

afterEach(async () => {
  await act(async () => { await i18n.changeLanguage('en') })
  localStorage.removeItem('bindery.lang')
})

describe('plurals', () => {
  it('picks the English form for the count', async () => {
    await i18nReady
    await i18n.changeLanguage('en')
    const one = i18n.t(plural, { count: 1 })
    const other = i18n.t(plural, { count: 2 })
    expect(one).not.toBe(other)
    expect(i18n.t(plural, { count: 0 })).toBe(other.replace('2', '0'))
  })

  // French and Spanish have a CLDR `many` form for exact millions and our
  // files carry only _one and _other. i18next 26 fell through to English
  // there; 27 uses the same language's _other.
  it.each([
    ['fr', 'Afficher 1000000 identifiants supplémentaires'],
    ['es', 'Mostrar 1000000 identificadores más'],
  ])('stays in %s for a count that needs the missing many form', async (language, expected) => {
    await i18n.changeLanguage(language)
    expect(i18n.t(plural, { count: 1_000_000 })).toBe(expected)
  })
})

describe('interpolation', () => {
  it('leaves values unescaped for React to escape, slashes and ampersands included', async () => {
    await i18n.changeLanguage('en')
    i18n.addResource('en', 'translation', 'test.value', 'Path: {{value}}')
    const value = `/books/Tom & Jerry's <b>"x"</b> {{other}}`
    expect(i18n.t('test.value', { value, other: 'no' })).toBe(`Path: ${value}`)
  })
})

describe('fallback', () => {
  it('has no empty translation, which would now fall back to English', () => {
    for (const [language, tree] of bundles) {
      expect(values(tree).filter(v => v === ''), language).toEqual([])
    }
  })

  it('uses English, then the default value, then the key', async () => {
    await i18n.changeLanguage('fr')
    i18n.addResource('en', 'translation', 'test.onlyInEnglish', 'English only')
    expect(i18n.t('test.onlyInEnglish')).toBe('English only')
    expect(i18n.t('test.nowhere', { defaultValue: 'Given' })).toBe('Given')
    expect(i18n.t('test.nowhere', 'Positional')).toBe('Positional')
    expect(i18n.t('test.nowhere')).toBe('test.nowhere')
    expect(i18n.t('test.nowhere', { defaultValue: '' })).toBe('')
  })

  it('does not put an error sentence in the UI for a key that names a group', async () => {
    await i18n.changeLanguage('en')
    expect(i18n.t('nav' as string)).toBe('nav')
    expect(i18n.t('nav' as string, { defaultValue: 'Nav' })).toBe('Nav')
  })
})

describe('language codes', () => {
  async function startWith(stored: string, browser: string) {
    vi.resetModules()
    localStorage.setItem('bindery.lang', stored)
    vi.spyOn(navigator, 'languages', 'get').mockReturnValue([browser])
    vi.spyOn(navigator, 'language', 'get').mockReturnValue(browser)
    const fresh = await import('./index')
    await fresh.i18nReady
    return fresh.default
  }

  afterEach(() => {
    vi.restoreAllMocks()
    vi.resetModules()
  })

  it.each([
    ['FR', 'fr'],
    ['tl', 'tl'],
  ])('resolves a stored %s to %s', async (stored, expected) => {
    const instance = await startWith(stored, 'en-US')
    expect(instance.resolvedLanguage).toBe(expected)
    expect(document.documentElement.lang).toBe(expected)
  })

  it('ignores a stored value that is not a language code', async () => {
    const instance = await startWith('"><img src=x>', 'sv-SE')
    expect(instance.language).toBe('sv-SE')
    expect(instance.resolvedLanguage).toBe('sv')
  })
})

describe('react binding', () => {
  function Probe() {
    const { t, i18n: bound } = useTranslation()
    return <p>{`${bound.resolvedLanguage}|${bound.language}|${t('nav.wanted')}`}</p>
  }

  it('re-renders on a language change with a matching t and i18n', async () => {
    await i18n.changeLanguage('en')
    render(<Probe />)
    expect(screen.getByText(`en|en|${i18n.t('nav.wanted')}`)).toBeInTheDocument()
    await act(async () => { await i18n.changeLanguage('sv') })
    expect(screen.getByText(`sv|sv|${i18n.t('nav.wanted')}`)).toBeInTheDocument()
  })
})
