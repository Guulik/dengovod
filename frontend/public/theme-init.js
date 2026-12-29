// Before CSS and React load, apply only a known preference from this browser.
try {
  const choice = localStorage.getItem('dengovod.theme')
  const dark = choice === 'dark' || (choice !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.dataset.theme = dark ? 'dark' : 'light'
} catch { /* The app handles unavailable storage and follows the system. */ }
