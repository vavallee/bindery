// The screen sizes and themes every layout check covers.
//
// A theme is how the app selects it: the OS colour scheme, unless the visitor
// chose one, which is stored under localStorage "bindery.theme" and toggles the
// "dark" class on <html> (web/src/theme.ts, web/public/theme-bootstrap.js).
// The fixtures set both, so a test only names the theme.
export interface Viewport {
  name: string
  width: number
  height: number
}

export const viewports: readonly Viewport[] = [
  { name: 'phone-small', width: 360, height: 740 },
  { name: 'phone', width: 390, height: 844 },
  { name: 'tablet', width: 768, height: 1024 },
  { name: 'laptop', width: 1280, height: 800 },
  { name: 'desktop', width: 1440, height: 900 },
]

export const themes = ['light', 'dark'] as const
export type Theme = (typeof themes)[number]

/** Find a viewport by name, so a spec reads `viewport('phone')`. */
export function viewport(name: string): Viewport {
  const v = viewports.find(x => x.name === name)
  if (!v) throw new Error(`no viewport named ${name}: ${viewports.map(x => x.name).join(', ')}`)
  return v
}
