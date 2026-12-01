import { act, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import i18n from '../../i18n'
import NavVisibilitySettings from './NavVisibilitySettings'

// Real i18n. The Navigation group's strings were keyed but missing from the
// other locales, so it read in English inside an otherwise French Settings.

afterEach(async () => {
  localStorage.clear()
  await act(async () => { await i18n.changeLanguage('en') })
})

describe('NavVisibilitySettings', () => {
  it('names the group and every page in English', async () => {
    await act(async () => { await i18n.changeLanguage('en') })
    render(<NavVisibilitySettings />)
    expect(screen.getByRole('group', { name: 'Navigation' })).toBeInTheDocument()
    expect(screen.getByText('Show in navigation')).toBeInTheDocument()
    for (const name of ['Dashboard', 'Import', 'Calendar', 'Discover']) {
      expect(screen.getByRole('checkbox', { name })).toBeChecked()
    }
  })

  it('reads in French', async () => {
    await act(async () => { await i18n.changeLanguage('fr') })
    render(<NavVisibilitySettings />)
    expect(screen.getByText('Afficher dans la navigation')).toBeInTheDocument()
    expect(screen.getByText(/Une page masquée reste accessible/)).toBeInTheDocument()
    for (const name of ['Tableau de bord', 'Importation', 'Calendrier', 'Découvrir']) {
      expect(screen.getByRole('checkbox', { name })).toBeInTheDocument()
    }
  })
})
