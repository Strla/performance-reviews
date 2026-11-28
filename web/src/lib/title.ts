import type { ParseKeys } from 'i18next'
import i18n from '@/i18n'

// A route's `head`: the page title, such as "Sign in · Performance Reviews". A child route's title wins.
export const pageTitle = (key: ParseKeys) => () => ({
  meta: [{ title: i18n.t('app.pageTitle', { page: i18n.t(key) }) }],
})
