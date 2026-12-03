// Client side copies of the server's write rules for Settings fields, so a value
// the server would refuse says why under the box without a request. The server
// stays the authority: these only mirror validateSettingValue.

// isIntInRange reports whether value is a whole number inside the bounds of a
// settings descriptor. An empty or missing bound is open on that side.
export function isIntInRange(value: string, min?: string | number, max?: string | number): boolean {
  if (!/^-?\d+$/.test(value)) return false
  const n = Number(value)
  return (!min || n >= Number(min)) && (!max || n <= Number(max))
}

// The browser does not know which OS the server runs on, so a POSIX path, a
// Windows drive path and a UNC path all pass here.
const ABSOLUTE_PATH_RE = /^(\/|[A-Za-z]:[\\/]|\\\\)/

// isAbsolutePathOrEmpty: empty clears the setting.
export function isAbsolutePathOrEmpty(value: string): boolean {
  return value === '' || ABSOLUTE_PATH_RE.test(value)
}

// areAbsolutePathLines is the same rule for a one path per line list.
export function areAbsolutePathLines(value: string): boolean {
  return value.split('\n').every(line => isAbsolutePathOrEmpty(line.trim()))
}
