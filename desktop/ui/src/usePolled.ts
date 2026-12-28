import { useCallback, useEffect, useState } from "react"

const EVERY = 2000

/** What `ask` returns, asked again and again while the window can be seen. `ask` must stay the same. */
export function usePolled<T>(ask: () => Promise<T>) {
  const [answer, setAnswer] = useState<T>()
  const [error, setError] = useState("")

  const refresh = useCallback(
    () =>
      ask().then(
        (next) => {
          // The same content is the same object, so nothing is drawn again.
          setAnswer((old) => (JSON.stringify(old) === JSON.stringify(next) ? old : next))
          setError("")
        },
        (e) => setError(String(e))
      ),
    [ask]
  )

  useEffect(() => {
    const look = () => void (document.hidden || refresh())
    look()
    const timer = setInterval(look, EVERY)
    document.addEventListener("visibilitychange", look)
    return () => {
      clearInterval(timer)
      document.removeEventListener("visibilitychange", look)
    }
  }, [refresh])

  return { answer, error, refresh }
}
