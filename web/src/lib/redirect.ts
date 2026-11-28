// Pages that signing in must not return to.
const signInPaths = new Set(['/sign-in', '/setup'])

// Returns where to go after signing in: a path on this site, or undefined. The router does not stop a
// redirect to another site, so anything else is dropped. Resolving against this site's origin catches
// absolute URLs and the forms browsers treat as another host ("//host", "/\host"); requiring a leading
// slash drops other schemes and relative paths.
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

  if (url.origin !== origin || signInPaths.has(url.pathname)) {
    return undefined
  }

  return url.pathname + url.search + url.hash
}
