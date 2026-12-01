// Chromium's virtual WebAuthn authenticator as the tests use it, for the DevTools protocol's
// WebAuthn.addVirtualAuthenticator: a platform authenticator with user verification that keeps discoverable
// passkeys and answers at once, as if a person had touched it. The component tests and the end-to-end tests
// share it.
export const virtualAuthenticatorOptions = {
  protocol: 'ctap2',
  ctap2Version: 'ctap2_1',
  transport: 'internal',
  hasResidentKey: true,
  hasUserVerification: true,
  isUserVerified: true,
  automaticPresenceSimulation: true,
} as const
