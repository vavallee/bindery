import { describe, expect, it } from 'vitest'
import { importChunks } from './folderImport'

describe('importChunks', () => {
  it('sends new books a few at a time and keeps one book together', () => {
    const batch: { bookId?: number; proposal?: { foreignBookId: string } }[] = [{ bookId: 1 }]
    for (let i = 0; i < 7; i++) batch.push({ proposal: { foreignBookId: `b${i}` } })
    batch.push({ proposal: { foreignBookId: 'b0' } })
    const chunks = importChunks(batch)
    expect(chunks.map(c => c.length)).toEqual([1, 6, 2])
    expect(chunks[1].filter(b => b.proposal?.foreignBookId === 'b0')).toHaveLength(2)
  })
})
