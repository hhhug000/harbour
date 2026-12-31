import { useQuery } from "@tanstack/react-query"
import {
  Anchor,
  ArrowLeft,
  Blocks,
  Boxes,
  FolderGit2,
  Gauge,
  Globe,
  Hammer,
  KeyRound,
  Layers,
  LayoutGrid,
  LogOut,
  Menu,
  Rocket,
  ScrollText,
  Server,
  Settings,
  Settings2,
  Signature,
  TrendingUp,
  UserRound,
  Users,
  Variable,
  X,
} from "lucide-react"
import { type ComponentType, type ReactNode, useEffect, useState } from "react"
import { Link, NavLink, useLocation } from "react-router"

import { useAction } from "@/components/common"
import { Button } from "@/components/ui/button"
import { api, type App, type User } from "@/lib/api"
import { cn } from "@/lib/utils"

type Item = [to: string, label: string, icon: ComponentType<{ className?: string }>]

const admin: [string, Item[]][] = [
  [
    "Manage",
    [
      ["/admin/servers", "Servers", Server],
      ["/admin/projects", "Project overrides", Boxes],
      ["/admin/people", "People", Users],
      ["/admin/names", "Names", Signature],
    ],
  ],
  [
    "Configure",
    [
      ["/admin/general", "General", Globe],
      ["/admin/sign-in", "Sign-in", KeyRound],
      ["/admin/rollouts", "Rollouts", Layers],
      ["/admin/builds", "Builds and registry", Hammer],
      ["/admin/limits", "Limits", Gauge],
      ["/admin/scaling", "Scaling", TrendingUp],
      ["/admin/github", "GitHub", FolderGit2],
      ["/admin/stack", "Set in the stack", Blocks],
    ],
  ],
]

function Items({ items }: { items: Item[] }) {
  return items.map(([to, label, Icon]) => (
    <NavLink
      key={to}
      to={to}
      end={to === "/" || /^\/projects\/[^/]+$/.test(to)}
      className={({ isActive }) =>
        cn(
          "flex items-center gap-2.5 rounded-md px-2.5 py-1.5 text-sm text-muted-foreground transition-colors outline-none hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50",
          isActive && "bg-accent font-medium text-foreground",
        )
      }
    >
      <Icon className="size-4 shrink-0" />
      {label}
    </NavLink>
  ))
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5">
      <p className="truncate px-2.5 pt-3 pb-1.5 text-xs font-medium text-muted-foreground">{title}</p>
      {children}
    </div>
  )
}

function Navigation({ me }: { me: User }) {
  const { pathname } = useLocation()
  const project = /^\/projects\/([^/]+)/.exec(pathname)?.[1]
  const app = useQuery({ queryKey: ["app", project], queryFn: () => api<App>("GET", `/apps/${project}`), enabled: !!project })
  const back = <Items items={[["/", "All projects", ArrowLeft]]} />
  if (project) {
    const at = `/projects/${project}`
    return (
      <>
        {back}
        <Group title={app.data?.name ?? "Project"}>
          <Items
            items={[
              [at, "Overview", LayoutGrid],
              [`${at}/deployments`, "Deployments", Rocket],
              [`${at}/logs`, "Logs", ScrollText],
              [`${at}/variables`, "Variables", Variable],
              [`${at}/settings`, "Settings", Settings],
            ]}
          />
        </Group>
      </>
    )
  }
  if (me.isAdmin && pathname.startsWith("/admin"))
    return (
      <>
        {back}
        {admin.map(([title, items]) => (
          <Group key={title} title={title}>
            <Items items={items} />
          </Group>
        ))}
      </>
    )
  const items: Item[] = [
    ["/", "Projects", LayoutGrid],
    ["/account", "Account", UserRound],
  ]
  if (me.isAdmin) items.push(["/admin", "Admin", Settings2])
  return <Items items={items} />
}

function Brand() {
  return (
    <Link to="/" className="flex items-center gap-2.5 font-semibold tracking-tight">
      <span className="grid size-7 place-items-center rounded-md bg-primary text-primary-foreground">
        <Anchor className="size-4" aria-hidden />
      </span>
      Harbour
    </Link>
  )
}

export function Shell({ me, children }: { me: User; children: ReactNode }) {
  const { pathname } = useLocation()
  const [open, setOpen] = useState(false)
  useEffect(() => setOpen(false), [pathname])
  const logout = useAction(
    () => api("POST", "/logout"),
    () => window.location.assign("/"),
  )
  return (
    <div className="min-h-svh md:grid md:grid-cols-[15rem_1fr]">
      <aside className="z-20 flex flex-col border-b bg-card md:sticky md:top-0 md:h-svh md:border-r md:border-b-0">
        <div className="flex h-14 shrink-0 items-center justify-between px-4 md:px-5">
          <Brand />
          <Button className="md:hidden" variant="ghost" size="icon" aria-label={open ? "Close menu" : "Open menu"} aria-expanded={open} onClick={() => setOpen(!open)}>
            {open ? <X aria-hidden /> : <Menu aria-hidden />}
          </Button>
        </div>
        <div className={cn("min-h-0 flex-1 flex-col md:flex", open ? "flex" : "hidden")}>
          <nav aria-label="Main" className="flex flex-1 flex-col gap-0.5 overflow-y-auto px-3 py-2">
            <Navigation me={me} />
          </nav>
          <div className="flex items-center gap-2.5 border-t p-3">
            <span className="grid size-8 shrink-0 place-items-center rounded-full bg-accent text-xs font-medium" aria-hidden>
              {me.name.slice(0, 2).toUpperCase()}
            </span>
            <Link to="/account" className="min-w-0 flex-1 text-sm">
              <span className="block truncate font-medium">{me.name}</span>
              <span className="block truncate text-xs text-muted-foreground">{me.email}</span>
            </Link>
            <Button variant="ghost" size="icon" aria-label="Sign out" title="Sign out" onClick={() => logout.mutate()}>
              <LogOut aria-hidden />
            </Button>
          </div>
        </div>
      </aside>
      <main className="mx-auto flex w-full max-w-6xl min-w-0 flex-col gap-6 px-4 py-8 sm:px-8 lg:py-10">{children}</main>
    </div>
  )
}
