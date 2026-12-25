"use client"

import { useNavigate } from "react-router-dom"
import {
  LogOutIcon,
  MoreVerticalIcon,
  SunMoonIcon,
} from "lucide-react"

import { useTheme, type Theme } from "@/components/theme-provider"
import { THEMES } from "@/components/themes"
import {
  ACCOUNT_NAV_ITEMS,
  ADMIN_CONSOLE_ENTRY,
} from "@/components/sidebar/nav-config"
import { usePermissions } from "@/hooks/usePermissions"
import { logout } from "@/lib/logout"

import {
  Avatar,
  AvatarFallback,
  AvatarImage,
} from "@/components/ui/avatar"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar"

/** Light, dark or whatever the device uses. The menu stays open, to compare. */
function ThemeSwitch() {
  const { theme, setTheme } = useTheme()
  return (
    <div className="flex items-center gap-2.5 py-0.5 pr-1.5 pl-3 text-sm font-medium">
      <SunMoonIcon className="size-4" />
      Theme
      <DropdownMenuRadioGroup
        aria-label="Theme"
        className="ml-auto flex gap-0.5 rounded-full bg-foreground/5 p-0.5"
        value={theme}
        onValueChange={(value) => setTheme(value as Theme)}
      >
        {THEMES.map(({ value, label, icon: Icon }) => (
          <DropdownMenuRadioItem
            key={value}
            value={value}
            aria-label={label}
            title={label}
            className="rounded-full p-1.5 text-muted-foreground data-checked:bg-background data-checked:text-foreground data-checked:shadow-sm [&_[data-slot$=indicator]]:hidden"
          >
            <Icon />
          </DropdownMenuRadioItem>
        ))}
      </DropdownMenuRadioGroup>
    </div>
  )
}

export function NavUser({
  user,
}: {
  user: {
    name: string
    email: string
    avatar: string
  }
}) {
  const { isMobile } = useSidebar()
  const navigate = useNavigate()
  const { can } = usePermissions()

  const pages = [...ACCOUNT_NAV_ITEMS, ADMIN_CONSOLE_ENTRY].filter(
    (item) => !item.requires || can(item.requires)
  )

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger className="w-full outline-none">
            <SidebarMenuButton
              render={<div />}
              size="lg"
              className="data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground"
            >
              <Avatar className="h-8 w-8 grayscale">
                <AvatarImage src={user.avatar} alt={user.name} />
                <AvatarFallback>{user.name.substring(0, 2).toUpperCase()}</AvatarFallback>
              </Avatar>
              <div className="grid flex-1 text-left text-sm leading-tight">
                <span className="truncate font-medium">{user.name}</span>
                <span className="truncate text-xs text-muted-foreground">
                  {user.email}
                </span>
              </div>
              <MoreVerticalIcon className="ml-auto size-4" />
            </SidebarMenuButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent
            className="w-(--radix-dropdown-menu-trigger-width) min-w-56"
            side={isMobile ? "bottom" : "right"}
            align="end"
            sideOffset={4}
          >
            <DropdownMenuGroup>
              <DropdownMenuLabel className="p-0 font-normal">
                <div className="flex items-center gap-2 px-1 py-1.5 text-left text-sm">
                  <Avatar className="h-8 w-8">
                    <AvatarImage src={user.avatar} alt={user.name} />
                    <AvatarFallback>{user.name.substring(0, 2).toUpperCase()}</AvatarFallback>
                  </Avatar>
                  <div className="grid flex-1 text-left text-sm leading-tight">
                    <span className="truncate font-medium">{user.name}</span>
                    <span className="truncate text-xs text-muted-foreground">
                      {user.email}
                    </span>
                  </div>
                </div>
              </DropdownMenuLabel>
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <ThemeSwitch />
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              {pages.map((item) => (
                <DropdownMenuItem
                  key={item.id}
                  onClick={() => navigate(item.path)}
                >
                  <item.icon />
                  {item.label}
                </DropdownMenuItem>
              ))}
              <DropdownMenuItem onClick={() => void logout()}>
                <LogOutIcon />
                Log out
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
    </SidebarMenu>
  )
}
