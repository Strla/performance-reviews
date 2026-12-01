// Pages that signing in must not return to: the sign-in pages, and the passkey step that follows them.
const signInPaths = new Set(['/sign-in', '/sign-in/code', '/setup', '/create-passkey'])

// Returns where to go after signing in: a path on this site, or undefined. Anything else is dropped, without
// relying on the router to refuse other sites. Resolving against this site's origin catches absolute URLs and
// the forms browsers treat as another host ("//host", "/\host"); requiring a leading slash drops other
// schemes and relative paths; and a result that resolves to "//host" (from "/.//host" and the like) is
// dropped too, since it would leave the site when used as an address.
export function safeRedirect(value: unknown, origin = window.location.origin): string | undefined {
  if (typeof value !== 'string' || !value.startsWith('/')) {
    return undefined
  }

  let url: URL
  try {
    url = new URL(value, origin)
  } catch {
    return undefined
  }

  const path = url.pathname + url.search + url.hash
  if (url.origin !== origin || path.startsWith('//') || signInPaths.has(url.pathname)) {
    return undefined
  }

  return path
}
