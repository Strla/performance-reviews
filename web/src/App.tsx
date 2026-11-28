import { useEffect, useState } from 'react'
import './App.css'

type Health = {
  status: 'ok' | 'unavailable'
  database: 'ok' | 'unreachable'
}

type HealthState =
  | { kind: 'loading' }
  | { kind: 'loaded'; health: Health }
  | { kind: 'failed' }

function healthMessage(state: HealthState) {
  if (state.kind === 'loading') {
    return 'Checking the API…'
  }

  if (state.kind === 'failed') {
    return 'The API is not reachable.'
  }

  if (state.health.database === 'unreachable') {
    return 'The API is up, but the database is unreachable.'
  }

  return 'The API and the database are healthy.'
}

function App() {
  const [state, setState] = useState<HealthState>({ kind: 'loading' })

  useEffect(() => {
    const controller = new AbortController()

    async function loadHealth() {
      try {
        const response = await fetch('/api/health', { signal: controller.signal })
        const health: Health = await response.json()
        setState({ kind: 'loaded', health })
      } catch {
        if (!controller.signal.aborted) {
          setState({ kind: 'failed' })
        }
      }
    }

    void loadHealth()

    return () => controller.abort()
  }, [])

  return (
    <main>
      <h1>Performance Reviews</h1>
      <p>Self-hosted reviews, 1:1s, goals and feedback. Work in progress.</p>
      <p className="health" data-state={state.kind}>
        {healthMessage(state)}
      </p>
    </main>
  )
}

export default App
