import { btn, btnSize } from '../../components/buttons'

// Neutral action button used across the page. Composed from the shared
// vocabulary rather than hand-rolled — this file used to define its own
// `actionBtnCls`/`dangerBtnCls`, which is exactly the drift buttons.ts exists
// to prevent.
export const actionBtnCls = `${btn.secondary} ${btnSize.md}`
