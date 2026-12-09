import { useSyncExternalStore } from 'react'

/** Tailwind's `sm`: below it is a phone. */
const SM_UP = '(min-width: 640px)'

function subscribe(onChange: () => void): () => void {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return () => {}
  const query = window.matchMedia(SM_UP)
  query.addEventListener('change', onChange)
  return () => query.removeEventListener('change', onChange)
}

function snapshot(): boolean {
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function' ? !window.matchMedia(SM_UP).matches : false
}

export function usePhone(): boolean {
  return useSyncExternalStore(subscribe, snapshot, () => false)
}
