import { sections, type useNavigation } from './useNavigation'
import './navigation.css'

export function Navigation({ active, open }: Pick<ReturnType<typeof useNavigation>, 'active' | 'open'>) {
  return <nav aria-label="Разделы" className="budget-nav fixed inset-x-0 bottom-0 z-30 grid grid-cols-4 gap-1 border-t border-stone-200 bg-white px-2 pt-1.5 shadow-[0_-3px_14px_#2925240a] lg:static lg:mb-5 lg:rounded-2xl lg:border lg:p-1.5">
    {sections.map(({ id, label, Icon }) => <a key={id} href={'#' + id}
      aria-current={id === active ? 'location' : undefined}
      onClick={event => { event.preventDefault(); open(id) }}
      className="flex min-h-12 flex-col items-center justify-center gap-1 rounded-xl text-xs font-semibold text-stone-600 hover:bg-stone-100 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-teal-700 aria-[current=location]:bg-teal-800 aria-[current=location]:text-white lg:flex-row lg:gap-2 lg:text-sm">
      <Icon size={19} aria-hidden />{label}
    </a>)}
  </nav>
}
