// Runs before the first paint, so the wrong theme never flashes. The rest is in `src/ui/theme.ts`.
// A file of its own, because the Content-Security-Policy forbids scripts in the page.
(() => {
  let choice = null
  try { choice = localStorage.getItem('theme') } catch { /* The browser forbids storage: follow the system. */ }
  const isLight = choice ? choice === 'light' : matchMedia('(prefers-color-scheme: light)').matches
  document.documentElement.dataset.theme = isLight ? 'light' : 'dark'
})()
