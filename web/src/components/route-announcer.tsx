import { useRouter } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'

// Tells screen-reader users that another page opened, as a browser does after a page load, which a navigation
// inside the app is not, and keeps keyboard focus somewhere useful (WCAG 2.4.3, Focus Order).
//
// When the element that had focus is gone, as after a button that led to another page, focus moves to the new
// page's heading, which screen readers then read, and the next Tab starts from there. When it is still there, as
// after a link in the sidebar, it stays, and the new page's title is announced instead. A page that moved focus
// to a heading itself has been read already. The first page needs neither: the browser announces it.
export function RouteAnnouncer() {
  const router = useRouter()
  const [arrivals, setArrivals] = useState(0)
  const region = useRef<HTMLDivElement>(null)

  useEffect(
    () =>
      router.subscribe('onRendered', ({ fromLocation, pathChanged }) => {
        if (fromLocation && pathChanged) setArrivals((count) => count + 1)
      }),
    [router],
  )

  // React runs the new page's effects, which may move focus, before this update renders. The live region's
  // text is written here, outside React: a new element for each page is announced even when two pages share a
  // title.
  useEffect(() => {
    if (arrivals === 0 || !region.current) return
    region.current.replaceChildren()

    const focused = document.activeElement
    if (focused instanceof HTMLHeadingElement) return

    const heading = document.querySelector<HTMLElement>('main h1') ?? document.querySelector<HTMLElement>('h1')
    if ((!focused || focused === document.body) && heading) {
      if (!heading.hasAttribute('tabindex')) heading.tabIndex = -1
      heading.focus({ preventScroll: true })
      return
    }

    const message = document.createElement('p')
    message.textContent = document.title
    region.current.append(message)
  }, [arrivals])

  // axe and screen readers count a live region as a landmark of its own, so it may sit outside <main>.
  return <div ref={region} aria-live="assertive" aria-atomic="true" className="sr-only" />
}
