// Sets the light or dark theme before the page paints, so it never flashes the wrong one. It is a file and
// not an inline script because the Content-Security-Policy forbids inline scripts. src/lib/theme.ts keeps
// the theme up to date afterwards.
;(function () {
  var stored = null
  try {
    stored = localStorage.getItem('theme')
  } catch {}
  var dark = stored === 'dark' || (stored !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.classList.toggle('dark', dark)
  document.documentElement.style.colorScheme = dark ? 'dark' : 'light'
})()
