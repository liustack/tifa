import { useRef, useSyncExternalStore, type ComponentType, type ReactNode } from 'react'

// clientOnly loads a component that needs browser APIs when its module initializes. The SSR
// bundle replaces *.client modules with stubs, so the fallback renders on the server and during
// hydration, and the component replaces it once its module has loaded in the browser.
//
// The loaded component and the request live in the closure, one set per clientOnly call. The
// request starts at the first render in the browser (as React.lazy does), never on the server and
// never when the module is evaluated. A mount after the load shows the component in its first
// commit. Hydration always uses the server snapshot, so it renders the fallback the server wrote.
export function clientOnly<P extends object>(
  load: () => Promise<{ default: ComponentType<P> }>,
  fallback: ReactNode,
) {
  let loaded: ComponentType<P> | undefined
  let request: Promise<void> | undefined
  let failed: { request: Promise<void>; error: unknown } | undefined
  const listeners = new Set<() => void>()
  const notify = () => listeners.forEach((listener) => listener())
  const subscribe = (listener: () => void) => {
    listeners.add(listener)
    return () => {
      listeners.delete(listener)
    }
  }
  const start = () => {
    const current: Promise<void> = load().then(
      (module) => {
        loaded = module.default
        notify()
      },
      (error) => {
        // Only the mounts that waited for this request see the error. A later mount starts again.
        failed = { request: current, error }
        request = undefined
        notify()
      },
    )
    request = current
  }
  return function ClientOnly(props: P) {
    const waitingFor = useRef<Promise<void>>(undefined)
    const Component = useSyncExternalStore(
      subscribe,
      () => loaded,
      () => undefined,
    )
    // The server and the first render of a hydration use the fallback. Only the browser loads.
    if (!Component && typeof document !== 'undefined') {
      if (failed && failed.request === waitingFor.current) throw failed.error
      if (!request) start()
      waitingFor.current = request
    }
    return Component ? <Component {...props} /> : fallback
  }
}
