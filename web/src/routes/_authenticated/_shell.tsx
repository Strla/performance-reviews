import { createFileRoute } from '@tanstack/react-router'
import { AppShell } from '@/components/app-shell'

// The sidebar and header around the signed-in pages.
export const Route = createFileRoute('/_authenticated/_shell')({
  component: AppShell,
})
