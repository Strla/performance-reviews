/// <reference types="@vitest/browser-playwright" />
import { onTestFinished } from 'vitest'
import { cdp } from 'vitest/browser'
import { ana, registrationOptions, type fakeApi } from '@/test/fake-api'

// Chromium's virtual WebAuthn authenticator, through the DevTools protocol: a platform authenticator with user
// verification that keeps discoverable passkeys and answers at once, as if a person had touched it. It is
// removed when the test ends.
export async function virtualAuthenticator() {
  await cdp().send('WebAuthn.enable', { enableUI: false })
  const { authenticatorId } = await cdp().send('WebAuthn.addVirtualAuthenticator', {
    options: {
      protocol: 'ctap2',
      ctap2Version: 'ctap2_1',
      transport: 'internal',
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  })

  onTestFinished(async () => {
    await cdp().send('WebAuthn.removeVirtualAuthenticator', { authenticatorId })
    await cdp().send('WebAuthn.disable')
  })

  return {
    credentials: async () => (await cdp().send('WebAuthn.getCredentials', { authenticatorId })).credentials,
  }
}

// Creates a passkey for Ana in the virtual authenticator, and registers it with the fake server unless
// `register` is false, as if she had added it earlier. The authenticator keeps one passkey per person, so a
// second one replaces the first there, while the fake server lists both.
export async function seedPasskey(
  api: ReturnType<typeof fakeApi>,
  { name = 'Chrome on macOS', synced = true, createdAt = new Date(), lastUsedAt, register = true }: {
    name?: string
    synced?: boolean
    createdAt?: Date
    lastUsedAt?: Date
    register?: boolean
  } = {},
) {
  const credential = (await navigator.credentials.create({
    publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(registrationOptions(ana, api.state.userHandle, [])),
  })) as PublicKeyCredential

  if (register) {
    api.state.passkeys.push({
      id: crypto.randomUUID(),
      name,
      synced,
      createdAt: createdAt.toISOString(),
      ...(lastUsedAt && { lastUsedAt: lastUsedAt.toISOString() }),
      credentialId: credential.id,
    })
  }

  return credential
}
