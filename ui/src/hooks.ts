import { useEffect, useLayoutEffect, useRef, useState } from 'react'

const POLL_MS = 2000

/** Calls load every two seconds. Keeps the last value while the control plane is unreachable. */
export function usePoll<T>(load: () => Promise<T>) {
  const [data, setData] = useState<T | null>(null)
  const [offline, setOffline] = useState(false)
  useEffect(() => {
    let timer: number
    let stopped = false
    const poll = async () => {
      try {
        const next = await load()
        if (stopped) return
        setData(next)
        setOffline(false)
      } catch {
        if (stopped) return
        setOffline(true)
      }
      timer = window.setTimeout(poll, POLL_MS)
    }
    void poll()
    return () => {
      stopped = true
      clearTimeout(timer)
    }
  }, [load])
  return { data, setData, offline }
}

/** The page and the instance in an address such as #/xds/orders-east-1. */
export function useRoute() {
  const [hash, setHash] = useState(location.hash)
  useEffect(() => {
    const update = () => setHash(location.hash)
    addEventListener('hashchange', update)
    return () => removeEventListener('hashchange', update)
  }, [])
  const [, page = '', instance = ''] = hash.split('/')
  return { page, instance }
}

/** The width of an element in pixels, 0 before it is known. */
export function useWidth<E extends Element>() {
  const ref = useRef<E>(null)
  const [width, setWidth] = useState(0)
  useLayoutEffect(() => {
    const element = ref.current!
    const measure = () => setWidth(element.clientWidth)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => observer.disconnect()
  }, [])
  return { ref, width }
}
