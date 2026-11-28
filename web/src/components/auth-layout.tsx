import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'

// A centred card for the pages people see before they are signed in.
export function AuthLayout({ title, description, children }: { title: string; description?: ReactNode; children?: ReactNode }) {
  const { t } = useTranslation()

  return (
    <div className="flex min-h-svh flex-col items-center justify-center gap-6 bg-muted p-6 md:p-10">
      <div className="flex w-full max-w-sm flex-col gap-6">
        <p className="self-center text-sm font-medium">{t('app.name')}</p>
        <main>
          <Card>
            <CardHeader>
              <CardTitle>
                <h1>{title}</h1>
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
