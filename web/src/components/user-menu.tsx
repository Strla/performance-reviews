import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { ChevronsUpDownIcon, LogOutIcon, MonitorIcon, MoonIcon, ShieldIcon, SunIcon } from 'lucide-react'
import type { ReactElement } from 'react'
import { useTranslation } from 'react-i18next'
import { signOut } from '@/api/gen/auth/auth.ts'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuLinkItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { useSidebar } from '@/components/ui/sidebar'
import { initials } from '@/lib/initials'
import { announceSessionChange, forgetSession, meQueryOptions } from '@/lib/session'
import { setTheme, useTheme, type Theme } from '@/lib/theme'

// The signed-in person's menu: who they are, their security settings, the theme and signing out. `trigger` is
// the element that opens it; `onNavigate` runs when a link in it is followed.
export function UserMenu({ trigger, onNavigate }: { trigger: ReactElement; onNavigate?: () => void }) {
  const { t } = useTranslation()
  const { data: me } = useQuery(meQueryOptions)
  const theme = useTheme()
  const { isMobile } = useSidebar()
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const signOutMutation = useMutation({
    mutationFn: () => signOut(),
    onSuccess: async () => {
      forgetSession(queryClient)
      announceSessionChange()
      await navigate({ to: '/sign-in', replace: true })
    },
  })

  // A failed sign-out leaves the person signed in, so the menu stays open and says so.
  const onOpenChange = (open: boolean) => {
    if (!open) {
      signOutMutation.reset()
    }
  }

  if (!me) {
    return null
  }

  return (
    <>
      <DropdownMenu onOpenChange={onOpenChange}>
        {/* The trigger's accessible name is the visible name and email, so voice control finds it by name. */}
        <DropdownMenuTrigger render={trigger}>
          <Avatar aria-hidden className="size-8 rounded-md">
            <AvatarFallback className="rounded-md text-xs">{initials(me.name)}</AvatarFallback>
          </Avatar>
          <span className="grid flex-1 text-left text-sm leading-tight">
            <span className="truncate font-medium">{me.name}</span>
            <span className="truncate text-xs text-muted-foreground">{me.email}</span>
          </span>
          <ChevronsUpDownIcon className="ml-auto size-4" />
        </DropdownMenuTrigger>
        {/* Beside the sidebar on a wide screen; above the button in the phone's sheet, which fills the width. */}
        <DropdownMenuContent side={isMobile ? 'top' : 'right'} align="end" className="min-w-56">
          <DropdownMenuGroup>
            <DropdownMenuLabel className="font-normal">
              <span className="block truncate text-sm font-medium text-foreground">{me.name}</span>
              <span className="block truncate text-xs">
                {me.email} · {t(`account.role.${me.role}`)}
              </span>
            </DropdownMenuLabel>
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuLinkItem render={<Link to="/settings/security" onClick={onNavigate} />}>
            <ShieldIcon />
            {t('account.security')}
          </DropdownMenuLinkItem>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuLabel>{t('theme.label')}</DropdownMenuLabel>
            <DropdownMenuRadioGroup value={theme} onValueChange={(value) => setTheme(value as Theme)}>
              <DropdownMenuRadioItem value="light">
                <SunIcon />
                {t('theme.light')}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="dark">
                <MoonIcon />
                {t('theme.dark')}
              </DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="system">
                <MonitorIcon />
                {t('theme.system')}
              </DropdownMenuRadioItem>
            </DropdownMenuRadioGroup>
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          {/* A failed sign-out says so in the item itself, which tries again: a menu may hold only menu items. */}
          <DropdownMenuItem
            closeOnClick={false}
            onClick={() => signOutMutation.mutate()}
            disabled={signOutMutation.isPending}
            className={signOutMutation.isError ? 'text-destructive' : undefined}
          >
            <LogOutIcon />
            {signOutMutation.isError ? t('account.signOutFailed') : t('account.signOut')}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      {/* Outside the menu, so that screen readers hear the failure. */}
      <p role="alert" className="sr-only">
        {signOutMutation.isError && t('account.signOutFailed')}
      </p>
    </>
  )
}
