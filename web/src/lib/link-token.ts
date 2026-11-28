import { useLocation, useNavigate } from '@tanstack/react-router'
import { useEffect, useState } from 'react'

// Returns the token from a fragment such as "#token=abc", or null.
export function tokenFromHash(hash: string): string | null {
  const token = new URLSearchParams(hash.replace(/^#/, '')).get('token')
  return token === null || token === '' ? null : token
}

// Reads the one-time token from the link's "#token=…" and removes the fragment from the address bar with a
// replace navigation, so a reload, the back button or a copied address cannot use it again. Browsers never
// send the fragment to a server, so the token stays out of access logs.
export function useLinkToken(): string | null {
  const fromHash = useLocation({ select: (location) => tokenFromHash(location.hash) })
  const navigate = useNavigate()
  const [token, setToken] = useState(fromHash)

  // Keeps the token once the fragment is gone; a new link opened in the same tab replaces it.
  if (fromHash !== null && fromHash !== token) {
    setToken(fromHash)
  }

  useEffect(() => {
    // Leaving out `hash` builds the same location without a fragment.
    if (fromHash !== null) {
      void navigate({ to: '.', search: true, replace: true })
    }
  }, [fromHash, navigate])

  return token
}
