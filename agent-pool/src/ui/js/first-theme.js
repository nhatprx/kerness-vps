// Runs before the first paint, so nobody sees the wrong theme for a moment. The rest is in `base/theme.mjs`.
// A file of its own instead of a script in the page, so that a Content-Security-Policy may forbid those.
(() => {
  let choice = null;
  try {
    choice = localStorage.getItem('ap.theme');
  } catch {
    // Storage is blocked: follow the system.
  }
  const isChosen = choice === 'light' || choice === 'dark';
  const system = matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
  document.documentElement.dataset.theme = isChosen ? choice : system;
})();
