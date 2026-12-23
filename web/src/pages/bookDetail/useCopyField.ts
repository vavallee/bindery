import { useState } from 'react'
import { useClipboardCopy } from '../../components/useClipboardCopy'

// Remembers WHICH value was copied: the clipboard status is shared, so without
// this every row's copy button flipped to "Copied" together.
export function useCopyField() {
  const clipboard = useClipboardCopy()
  const [copied, setCopied] = useState<string | null>(null)
  const copy = async (value: string) => {
    setCopied(value)
    await clipboard.copy(value)
  }
  return { status: clipboard.status, manualText: clipboard.manualText, copied, copy }
}
