import { Monitor, Moon, Sun } from 'lucide-react'
import { useState } from 'react'

const choices = [
  { value: 'system', label: 'Системная', Icon: Monitor },
  { value: 'light', label: 'Светлая', Icon: Sun },
  { value: 'dark', label: 'Тёмная', Icon: Moon },
] as const
type Theme = typeof choices[number]['value']

const key = 'dengovod.theme'
const system = window.matchMedia?.('(prefers-color-scheme: dark)')

function readTheme(): Theme {
  try {
    const saved = localStorage.getItem(key)
    if (saved === 'light' || saved === 'dark') return saved
  } catch { /* Storage may be unavailable in private browsing. */ }
  return 'system'
}

// The settings dialog unmounts on close. Keep the preference for this page.
let preference = readTheme()
let temporary = false

function applyTheme() {
  const dark = preference === 'system' ? system?.matches : preference === 'dark'
  const root = document.documentElement
  root.dataset.theme = dark ? 'dark' : 'light'
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', dark ? '#111817' : '#f4f1e9')
}

// Also runs when the early, network-only script is unavailable in the offline shell.
applyTheme()
system?.addEventListener('change', applyTheme)

export function ThemeControl() {
  const [selected, setSelected] = useState(preference)
  function choose(value: Theme) {
    preference = value
    try {
      localStorage.setItem(key, value)
      temporary = false
    } catch {
      temporary = true
    }
    applyTheme()
    setSelected(value)
  }

  return <fieldset className="mb-6 min-w-0 border-b border-stone-200 pb-5">
    <legend className="font-bold">Тема оформления</legend>
    <div className="mt-2 grid grid-cols-3 gap-1 rounded-2xl bg-stone-100 p-1">
      {choices.map(({ value, label, Icon }) => <label key={value}
        className="flex min-h-11 cursor-pointer flex-col items-center justify-center gap-1 rounded-xl py-2 text-xs font-semibold text-stone-700 has-checked:bg-teal-800 has-checked:text-white has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-teal-700 sm:flex-row sm:gap-2 sm:text-sm">
        <input type="radio" name="theme" value={value} checked={value === selected}
          onChange={() => choose(value)} className="sr-only" />
        <Icon size={17} aria-hidden />{label}
      </label>)}
    </div>
    {temporary && <p role="status" className="mt-2 text-sm text-amber-900">Не удалось сохранить тему. Выбор действует до перезагрузки страницы.</p>}
  </fieldset>
}
