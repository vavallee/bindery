// Mirrors canonicalServiceURL in internal/api/service_url_change.go, which
// decides whether saving a URL drops the credential saved for the old one. Only
// used to say so before the person presses Save: the server is the authority.
function canonical(raw: string): string {
  const text = raw.trim()
  try {
    const u = new URL(text)
    return u.host ? `${u.protocol}//${u.host}${u.pathname.replace(/\/+$/, '')}` : text
  } catch {
    return text
  }
}

export function sameServiceURL(a: string, b: string): boolean {
  return canonical(a) === canonical(b)
}
