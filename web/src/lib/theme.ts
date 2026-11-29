import { useSyncExternalStore } from 'react'

export type Theme = 'light' | 'dark' | 'system'

const storageKey = 'theme'
const darkScheme = matchMedia('(prefers-color-scheme: dark)')
const listeners = new Set<() => void>()

function read(): Theme {
  try {
    const value = localStorage.getItem(storageKey)
    return value === 'light' || value === 'dark' ? value : 'system'
  } catch {
    return 'system'
  }
}

function apply(theme: Theme) {
  const dark = theme === 'dark' || (theme === 'system' && darkScheme.matches)
  document.documentElement.classList.toggle('dark', dark)
  // A CSSOM property, not a style attribute, so the Content-Security-Policy allows it.
  document.documentElement.style.colorScheme = dark ? 'dark' : 'light'
}

function notify() {
  listeners.forEach((listener) => listener())
}

// Follows the system setting, and a choice made in another tab (a null key means that tab cleared storage).
darkScheme.addEventListener('change', () => apply(read()))
window.addEventListener('storage', (event) => {
  if (event.key === storageKey || event.key === null) {
    apply(read())
    notify()
  }
})

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function setTheme(theme: Theme) {
  try {
    if (theme === 'system') {
      localStorage.removeItem(storageKey)
    } else {
      localStorage.setItem(storageKey, theme)
    }
  } catch {
    // Storage is unavailable (private mode): the choice lasts for this page only.
  }

  apply(theme)
  notify()
}

export function useTheme(): Theme {
  return useSyncExternalStore(subscribe, read)
}
