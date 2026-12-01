import { useEffect, useRef, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'

// A centred card for the pages people see before they are signed in. With `announce`, the title takes focus
// when the card appears, so a screen reader reads it after the page changed without a navigation.
export function AuthLayout({
  title,
  description,
  announce = false,
  children,
}: {
  title: string
  description?: ReactNode
  announce?: boolean
  children?: ReactNode
}) {
  const { t } = useTranslation()
  const heading = useRef<HTMLHeadingElement>(null)

  useEffect(() => {
    if (announce) {
      heading.current?.focus()
    }
  }, [announce])

  return (
    <div className="flex min-h-svh flex-col items-center justify-center gap-6 bg-muted p-6 md:p-10">
      <div className="flex w-full max-w-sm flex-col gap-6">
        <header className="self-center">
          <p className="text-sm font-medium">{t('app.name')}</p>
        </header>
        <main>
          <Card>
            <CardHeader>
              <CardTitle>
                <h1 ref={heading} tabIndex={announce ? -1 : undefined} className="outline-none">
                  {title}
                </h1>
              </CardTitle>
              {description && <CardDescription>{description}</CardDescription>}
            </CardHeader>
            {children && <CardContent>{children}</CardContent>}
          </Card>
        </main>
      </div>
    </div>
  )
}
