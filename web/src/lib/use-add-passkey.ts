import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { createPasskey as addPasskey, getListPasskeysQueryKey, startPasskeyRegistration } from '@/api/gen/passkeys/passkeys.ts'
import { needsSignInAgain } from '@/lib/errors'
import { cancelPasskeyRequest, createPasskey, defaultPasskeyName, passkeyErrorMessage, type PasskeyStep } from '@/lib/passkeys'

// A failed attempt to add a passkey, with the step it failed at, which decides what to tell the person.
export class AddPasskeyError extends Error {
  readonly step: PasskeyStep

  constructor(step: PasskeyStep, options: { cause: unknown }) {
    super(`adding a passkey failed at ${step}`, options)
    this.step = step
  }
}

// Adds a passkey for the signed-in person: the server's options, the browser's passkey dialog, then the
// server again, under a name from where it was created. `problem` says what went wrong, if anything worth
// saying. Leaving the page cancels a passkey request the browser is still showing.
export function useAddPasskey() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const mutation = useMutation({
    mutationFn: async () => {
      let options
      try {
        options = await startPasskeyRegistration()
      } catch (cause) {
        throw new AddPasskeyError('addStart', { cause })
      }

      try {
        const credential = await createPasskey(options)
        return await addPasskey({ name: defaultPasskeyName(t), credential })
      } catch (cause) {
        throw new AddPasskeyError('addFinish', { cause })
      }
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: getListPasskeysQueryKey() }),
  })

  useEffect(() => cancelPasskeyRequest, [])

  const error = mutation.error
  const signInAgain = needsSignInAgain(error)
  const problem = error instanceof AddPasskeyError && !signInAgain ? passkeyErrorMessage(t, error.cause, error.step) : null

  return { ...mutation, problem, signInAgain }
}
