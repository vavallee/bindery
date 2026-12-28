import type { ReactNode } from 'react'
import { useParams } from 'react-router'
import DetailNotFound from './DetailNotFound'

// A detail route whose :id is not a positive whole number can only be a wrong
// link. Say so without asking the API about NaN.
export default function RequireRecordId({ kind, children }: { kind: 'author' | 'book'; children: ReactNode }) {
  const { id } = useParams<{ id: string }>()
  if (!/^[1-9]\d*$/.test(id ?? '')) return <DetailNotFound kind={kind} />
  return <>{children}</>
}
