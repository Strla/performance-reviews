import { useGetHealth } from './api/gen/health/health.ts'
import type { GetHealthQueryError } from './api/gen/health/health.ts'
import type { Health } from './api/gen/model/health.zod.ts'
import './App.css'

type HealthState =
  | { kind: 'loading' }
  | { kind: 'loaded'; health: Health }
  | { kind: 'failed' }

function healthState(data: Health | undefined, error: GetHealthQueryError | null): HealthState {
  if (error) {
    const info = error.info
    return info && 'database' in info ? { kind: 'loaded', health: info } : { kind: 'failed' }
  }

  return data ? { kind: 'loaded', health: data } : { kind: 'loading' }
}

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
  const { data, error } = useGetHealth({ query: { retry: false } })
  const state = healthState(data, error)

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
