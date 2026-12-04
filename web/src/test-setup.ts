import '@testing-library/jest-dom/vitest'
import { cleanup } from '@testing-library/react'
import { afterEach, vi } from 'vitest'

// Node 25 exposes an incomplete native localStorage without --localstorage-file.
// Give the browser test environment standard per-suite Storage semantics.
const storage = new Map<string, string>()
Object.defineProperty(window, 'localStorage', { configurable: true, value: {
  getItem: (key: string) => storage.get(key) ?? null,
  setItem: (key: string, value: string) => { storage.set(key, String(value)) },
  removeItem: (key: string) => { storage.delete(key) },
  clear: () => storage.clear(),
  key: (index: number) => [...storage.keys()][index] ?? null,
  get length() { return storage.size },
} })

afterEach(() => { cleanup(); window.history.replaceState(null,'','/'); window.localStorage.clear(); vi.restoreAllMocks(); vi.useRealTimers() })
