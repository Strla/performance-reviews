import { useGetHealth } from './api/gen/health/health.ts'
import type { GetHealthQueryError } from './api/gen/health/health.ts'
import { Health } from './api/gen/model/health.zod.ts'
import './App.css'

type HealthState =
  | { kind: 'loading' }
  | { kind: 'loaded'; health: Health }
  | { kind: 'failed'; answered: boolean }

function healthState(data: Health | undefined, error: GetHealthQueryError | null): HealthState {
  if (error) {
    const reported = Health.safeParse(error.info)
    if (reported.success) {
      return { kind: 'loaded', health: reported.data }
    }

    // The generated client sets status only when the server answered with an error.
    return { kind: 'failed', answered: error.status !== undefined }
  }

  return data ? { kind: 'loaded', health: data } : { kind: 'loading' }
}

function healthMessage(state: HealthState) {
  if (state.kind === 'loading') {
    return 'Checking the API…'
  }

  if (state.kind === 'failed') {
    return state.answered ? 'The API reported an error.' : 'The API is not reachable.'
  }

  if (state.health.database === 'unreachable') {
    return 'The API is up, but the database is unreachable.'
  }

  if (state.health.status !== 'ok') {
    return 'The API is up but reports a problem.'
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
