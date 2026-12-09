import type { ManagedUser } from '../api/client'

// userNames splits an account into the name to lead with and the other things
// that identify it. An OIDC account's username can be a bare subject ID, so the
// display name or email comes first where the provider supplied one (#4400).
export function userNames(u: ManagedUser): { primary: string; others: string[] } {
  const [primary, ...others] = [...new Set([u.displayName, u.email, u.username].filter((v): v is string => !!v))]
  return { primary, others }
}

// userLabel is the one line form, for confirms, prompts and control labels. The
// username always stays in it: it is unique, a display name is not.
export function userLabel(u: ManagedUser): string {
  const { primary, others } = userNames(u)
  return others.length ? `${primary} (${others.join(', ')})` : primary
}
