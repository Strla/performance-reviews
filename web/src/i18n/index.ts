import i18n from 'i18next'
import { initReactI18next } from 'react-i18next'
import { config } from 'zod'
import en from './locales/en/translation.json'

export const defaultNS = 'translation'
export const resources = { en: { translation: en } } as const

void i18n.use(initReactI18next).init({
  lng: 'en',
  fallbackLng: 'en',
  supportedLngs: ['en'],
  defaultNS,
  resources,
  // The texts are bundled, so i18next is ready before the first render.
  initAsync: false,
  // React escapes what it renders already.
  interpolation: { escapeValue: false },
})

// Zod's validation messages, translated when a form is validated. Returning undefined keeps Zod's own.
config({
  customError: (issue) => {
    switch (issue.code) {
      case 'too_small':
        return issue.origin === 'string' && issue.minimum === 1
          ? i18n.t('validation.required')
          : i18n.t('validation.tooShort', { minimum: Number(issue.minimum) })
      case 'too_big':
        return i18n.t('validation.tooLong', { maximum: Number(issue.maximum) })
      case 'invalid_format':
        return issue.format === 'email' ? i18n.t('validation.email') : i18n.t('validation.invalid')
      default:
        return undefined
    }
  },
})

export default i18n
