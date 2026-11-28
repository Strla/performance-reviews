import 'i18next'
import type { defaultNS, resources } from './index.ts'

// Makes t() check translation keys and their {{values}} at compile time.
declare module 'i18next' {
  interface CustomTypeOptions {
    defaultNS: typeof defaultNS
    resources: (typeof resources)['en']
  }
}
