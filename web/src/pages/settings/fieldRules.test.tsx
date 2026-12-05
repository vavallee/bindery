import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import '../../i18n'
import { api, SettingDescriptor } from '../../api/client'
import AdvancedTab from './AdvancedTab'
import CalibreTab from './CalibreTab'
import NamingTab from './NamingTab'
import LogsTab from './LogsTab'
import RootFoldersTab from './RootFoldersTab'
import { areAbsolutePathLines, isAbsolutePathOrEmpty, isIntInRange } from './fieldRules'
import { audiobookFileTemplateHasPart, renderAudiobookFileName } from './namingTemplate'

// Values the server refuses are refused under the box, with the reason, and no
// request is sent.

vi.mock('../../auth/AuthContext', () => ({
  useAuth: () => ({ isAdmin: true, role: 'admin', loading: false }),
}))

const stall: SettingDescriptor = {
  key: 'stall.timeout_minutes', type: 'int', default: '120', min: '1', description: 'd',
  restartRequired: false, state: 'active', secret: false, adminOnly: false, writable: true,
}

function stored(values: Record<string, string>) {
  vi.spyOn(api, 'listSettings').mockResolvedValue(Object.entries(values).map(([key, value]) => ({ key, value })))
}

function commit(el: Element, value: string) {
  fireEvent.change(el, { target: { value } })
  fireEvent.keyDown(el, { key: 'Enter' })
  fireEvent.blur(el)
}

const status = () => screen.getByTestId('commit-status')

beforeEach(() => {
  vi.restoreAllMocks()
  vi.spyOn(console, 'error').mockImplementation(() => {})
  vi.spyOn(api, 'setSetting').mockResolvedValue(undefined)
  stored({})
})

describe('field rules', () => {
  it('bounds whole numbers', () => {
    expect(isIntInRange('1', '1', '365')).toBe(true)
    expect(isIntInRange('365', 1, 365)).toBe(true)
    for (const bad of ['0', '366', '1.5', '1e2', '', 'soon']) expect(isIntInRange(bad, 1, 365)).toBe(false)
    expect(isIntInRange('9999', '1')).toBe(true)
  })

  it('wants absolute paths, in either platform style, and lets empty clear', () => {
    for (const ok of ['', '/books', 'C:\\books', 'd:/books', '\\\\nas\\books']) expect(isAbsolutePathOrEmpty(ok)).toBe(true)
    for (const bad of ['..', '../etc', 'books', './books', 'C:books', ' ']) expect(isAbsolutePathOrEmpty(bad)).toBe(false)
    expect(areAbsolutePathLines('/a\n\n /b \n')).toBe(true)
    expect(areAbsolutePathLines('/a\nb')).toBe(false)
  })

  it('mirrors the per track filename renderer', () => {
    // The same cases as TestAudiobookFileNamePreviewDriftGuard in Go.
    expect(renderAudiobookFileName('{Title} - Part {Part:3}.{ext}')).toBe('Sample Book - Part 001.m4b')
    expect(renderAudiobookFileName('{Title}{ - Pt. Part:2}.{ext}')).toBe('Sample Book - Pt. 01.m4b')
    expect(renderAudiobookFileName('{Author}/{Part} {Title}.{ext}')).toBe('1 Sample Book.m4b')
    expect(audiobookFileTemplateHasPart('{Title}{ - Pt. Part:3}')).toBe(true)
    expect(audiobookFileTemplateHasPart('{Title} Part.{ext}')).toBe(false)
  })
})

describe('numeric bounds', () => {
  it('Advanced refuses a value under the displayed minimum and says the range', async () => {
    vi.spyOn(api, 'listSettingDescriptors').mockResolvedValue([stall])
    render(<AdvancedTab />)
    commit(await screen.findByLabelText('stall.timeout_minutes'), '0')
    expect(status()).toHaveTextContent('Enter a whole number of 1 or more.')
    expect(api.setSetting).not.toHaveBeenCalled()
    commit(screen.getByLabelText('stall.timeout_minutes'), '30')
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('stall.timeout_minutes', '30'))
  })

  it('Advanced shows an already stored out of range value with a note', async () => {
    vi.spyOn(api, 'listSettingDescriptors').mockResolvedValue([stall])
    stored({ 'stall.timeout_minutes': '0' })
    render(<AdvancedTab />)
    expect(await screen.findByText(/The stored value 0 is not allowed/)).toBeInTheDocument()
    expect(screen.getByLabelText('stall.timeout_minutes')).toHaveValue(0)
  })

  it('Log retention states the range and reserves room for its status', async () => {
    vi.spyOn(api, 'getLogs').mockResolvedValue([])
    vi.spyOn(api, 'getLogLevel').mockResolvedValue({ level: 'WARN' })
    vi.spyOn(api, 'listBackups').mockResolvedValue([])
    stored({ 'log.retention_days': '900' })
    render(<LogsTab />)
    expect(await screen.findByText(/The stored value 900 is outside 1 to 365/)).toBeInTheDocument()
    const input = screen.getByLabelText('Keep log entries for')
    // The slot is there before there is any status, so nothing moves later.
    expect(screen.queryByTestId('commit-status')).not.toBeInTheDocument()
    commit(input, '400')
    expect(status()).toHaveTextContent('Enter a whole number from 1 to 365.')
    expect(screen.getByTestId('commit-status-slot')).toContainElement(status())
    expect(api.setSetting).not.toHaveBeenCalled()
    commit(input, '30')
    await waitFor(() => expect(screen.queryByText(/The stored value 900/)).not.toBeInTheDocument())
  })
})

describe('absolute paths', () => {
  it('the CWA ingest folder refuses a relative path', async () => {
    vi.spyOn(api, 'calibreImportStatus').mockResolvedValue({ running: false } as never)
    vi.spyOn(api, 'calibreSyncStatus').mockResolvedValue({ running: false } as never)
    vi.spyOn(api, 'calibreRuns').mockResolvedValue([])
    render(<CalibreTab />)
    const input = await screen.findByLabelText('Ingest folder path')
    commit(input, '..')
    expect(status()).toHaveTextContent('Enter an absolute path')
    expect(api.setSetting).not.toHaveBeenCalled()
  })

  // One case per field: each has its own validate prop to lose.
  it.each([
    ['import.drop_folder', 'relative/drop'],
    ['import.audiobook.drop_folder', 'relative/drop'],
    ['import.source_folders', '/books\nrelative'],
  ])('%s refuses a relative path', async (key, value) => {
    stored({ 'import.mode': 'external', 'import.audiobook.mode': 'external' })
    render(<NamingTab />)
    const control = () => document.getElementById(key)?.querySelector('input, textarea')
    await waitFor(() => expect(control()).toBeInTheDocument())
    fireEvent.change(control()!, { target: { value } })
    fireEvent.blur(control()!)
    expect(status()).toHaveTextContent(/(Enter|Each line must be) an absolute path/)
    expect(api.setSetting).not.toHaveBeenCalled()
  })

  it.each([
    ['Library path', 'relative/library'],
    ['Binary path (optional)', 'calibredb'],
  ])('Calibre %s refuses a relative path', async (label, value) => {
    stored({ 'calibre.mode': 'calibredb' })
    vi.spyOn(api, 'calibreImportStatus').mockResolvedValue({ running: false } as never)
    vi.spyOn(api, 'calibreSyncStatus').mockResolvedValue({ running: false } as never)
    vi.spyOn(api, 'calibreRuns').mockResolvedValue([])
    vi.spyOn(api, 'testCalibre').mockResolvedValue({} as never)
    render(<CalibreTab />)
    commit(await screen.findByLabelText(label), value)
    expect(status()).toHaveTextContent('Enter an absolute path')
    expect(api.setSetting).not.toHaveBeenCalled()
  })

  it.each([
    ['calibredb', 'Library path', '/books/library'],
    ['calibredb', 'Binary path (optional)', '/usr/bin/calibredb'],
    ['off', 'Ingest folder path', '/books/ingest'],
  ])('in %s mode, Escape after a refused %s drops the server reason', async (mode, label, value) => {
    stored({ 'calibre.mode': mode })
    vi.mocked(api.setSetting).mockRejectedValue(new Error('the server says why'))
    vi.spyOn(api, 'calibreImportStatus').mockResolvedValue({ running: false } as never)
    vi.spyOn(api, 'calibreSyncStatus').mockResolvedValue({ running: false } as never)
    vi.spyOn(api, 'calibreRuns').mockResolvedValue([])
    vi.spyOn(api, 'testCalibre').mockResolvedValue({} as never)
    render(<CalibreTab />)
    const input = await screen.findByLabelText(label)
    commit(input, value)
    expect(await screen.findByText('the server says why')).toBeInTheDocument()
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(input).toHaveValue('')
    expect(screen.queryByText('the server says why')).not.toBeInTheDocument()
  })

  it('the add root folder form refuses a relative path', async () => {
    const add = vi.spyOn(api, 'addRootFolder')
    vi.spyOn(api, 'listRootFolders').mockResolvedValue([])
    const { container } = render(<RootFoldersTab />)
    const input = container.querySelector('form input')!
    fireEvent.change(input, { target: { value: 'books' } })
    fireEvent.submit(container.querySelector('form')!)
    expect(await screen.findByText(/Enter an absolute path, such as \/books\. On Windows use a drive letter or UNC path/)).toBeInTheDocument()
    expect(add).not.toHaveBeenCalled()
  })
})

describe('audiobook file naming', () => {
  const field = () => document.querySelector<HTMLInputElement>('#naming\\.audiobook_file_template input')!

  it('asks for {Part} before sending anything, and previews a good template', async () => {
    render(<NamingTab />)
    await waitFor(() => expect(field()).toBeInTheDocument())
    commit(field(), '{Title}.{ext}')
    expect(status()).toHaveTextContent('must include a {Part} token')
    expect(api.setSetting).not.toHaveBeenCalled()
    commit(field(), '{Title} {Part:2}.{ext}')
    expect(screen.getByTestId('naming-preview-audiobook-file')).toHaveTextContent('Sample Book 01.m4b')
    await waitFor(() => expect(api.setSetting).toHaveBeenCalled())
  })

  it('drops the server reason when Escape undoes a refused template', async () => {
    vi.mocked(api.setSetting).mockRejectedValue(new Error('the server says why'))
    render(<NamingTab />)
    await waitFor(() => expect(field()).toBeInTheDocument())
    commit(field(), '{Part}.{ext}')
    expect(await screen.findByText('the server says why')).toBeInTheDocument()
    fireEvent.keyDown(field(), { key: 'Escape' })
    expect(field()).toHaveValue('')
    expect(screen.queryByText('the server says why')).not.toBeInTheDocument()
  })

  it('shows the reason the server gives under the box', async () => {
    vi.mocked(api.setSetting).mockRejectedValue(new Error('the server says why'))
    render(<NamingTab />)
    await waitFor(() => expect(field()).toBeInTheDocument())
    commit(field(), '{Part}.{ext}')
    expect(await screen.findByText('the server says why')).toBeInTheDocument()
  })
})
