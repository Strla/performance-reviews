import { useQuery } from '@tanstack/react-query'
import { Link, Outlet } from '@tanstack/react-router'
import { HouseIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarRail,
  SidebarTrigger,
  useSidebar,
} from '@/components/ui/sidebar'
import { TooltipProvider } from '@/components/ui/tooltip'
import { UserMenu } from '@/components/user-menu'
import { firstLetter } from '@/lib/initials'
import { meQueryOptions } from '@/lib/session'

// The frame around every signed-in page: a sidebar that collapses to icons (a sheet on phones) with the
// organization, the navigation and the account menu.
export function AppShell() {
  return (
    <TooltipProvider>
      <SidebarProvider>
        <AppSidebar />
        <SidebarInset>
          <header className="flex h-12 shrink-0 items-center gap-2 border-b px-4">
            <SidebarTrigger className="-ml-1" />
          </header>
          <div className="flex-1 p-6">
            <Outlet />
          </div>
        </SidebarInset>
      </SidebarProvider>
    </TooltipProvider>
  )
}

function AppSidebar() {
  const { t } = useTranslation()
  const { data: me } = useQuery(meQueryOptions)
  const { setOpenMobile } = useSidebar()
  // On a phone the sidebar is a sheet over the page; it closes once a link in it is followed, also a link to
  // the page already open.
  const closeSheet = () => setOpenMobile(false)

  return (
    <Sidebar collapsible="icon">
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton size="lg" render={<Link to="/" onClick={closeSheet} />}>
              <span
                aria-hidden
                className="flex aspect-square size-8 items-center justify-center rounded-md bg-primary text-sm font-semibold text-primary-foreground"
              >
                {me && firstLetter(me.organizationName)}
              </span>
              <span className="grid flex-1 text-left text-sm leading-tight">
                <span className="truncate font-medium">{me?.organizationName}</span>
                <span className="truncate text-xs text-muted-foreground">{t('app.name')}</span>
              </span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <SidebarContent>
        <SidebarGroup>
          <nav aria-label={t('nav.label')}>
            <SidebarMenu>
              <SidebarMenuItem>
                {/* Link marks itself aria-current="page" when active; data-active styles it. */}
                <SidebarMenuButton
                  tooltip={t('nav.home')}
                  render={<Link to="/" onClick={closeSheet} activeOptions={{ exact: true }} activeProps={{ 'data-active': true }} />}
                >
                  <HouseIcon />
                  <span>{t('nav.home')}</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
            </SidebarMenu>
          </nav>
        </SidebarGroup>
      </SidebarContent>
      <SidebarFooter>
        <SidebarMenu>
          <SidebarMenuItem>
            <UserMenu trigger={<SidebarMenuButton size="lg" />} onNavigate={closeSheet} />
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  )
}
