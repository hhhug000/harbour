import { useQuery } from "@tanstack/react-query"
import { Anchor, LogOut } from "lucide-react"
import { Link, NavLink, Route, Routes, useSearchParams } from "react-router"

import { ErrorText, useAction } from "@/components/common"
import { Button } from "@/components/ui/button"
import { api, ApiError, type User } from "@/lib/api"
import { cn } from "@/lib/utils"
import { Account } from "@/pages/account"
import { Admin } from "@/pages/admin"
import { AppPage } from "@/pages/app"
import { AppsPage } from "@/pages/apps"
import { DeploymentPage } from "@/pages/deployment"
import { NewApp } from "@/pages/new-app"
import { SignIn } from "@/pages/sign-in"

const problems: Record<string, string> = {
  login_failed: "Sign-in did not work. The Harbour log has the details.",
  login_expired: "That sign-in request expired. Try again.",
  signup_closed: "There is no Harbour account for you. Ask an administrator.",
  account_disabled: "Your account is disabled.",
  identity_in_use: "That login already belongs to another Harbour account.",
  unknown_provider: "That login provider is not set up.",
  github_failed: "GitHub could not be linked. The Harbour log has the details.",
}

function Problem() {
  const [params] = useSearchParams()
  const code = params.get("error")
  return code ? <ErrorText error={problems[code] ?? "Something went wrong."} /> : null
}

export function App() {
  const me = useQuery({ queryKey: ["me"], queryFn: () => api<User>("GET", "/me"), retry: false, staleTime: 60_000 })
  const logout = useAction(
    () => api("POST", "/logout"),
    () => window.location.assign("/"),
  )

  if (me.isPending) return null
  if (me.isError) {
    if (me.error instanceof ApiError && me.error.status === 401)
      return (
        <SignIn>
          <Problem />
        </SignIn>
      )
    return (
      <main className="p-8">
        <ErrorText error="Harbour is not responding. This page will work again once it is back." />
        <Button className="mt-4" variant="outline" onClick={() => me.refetch()}>
          Try again
        </Button>
      </main>
    )
  }
  const nav = ({ isActive }: { isActive: boolean }) =>
    cn("rounded-md px-3 py-1.5 text-sm hover:bg-accent", isActive && "bg-accent font-medium")

  return (
    <>
      <header className="border-b">
        <div className="mx-auto flex max-w-5xl flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
          <Link to="/" className="flex items-center gap-2 font-semibold">
            <Anchor className="size-4" aria-hidden /> Harbour
          </Link>
          <nav className="flex gap-1">
            <NavLink to="/" end className={nav}>
              Apps
            </NavLink>
            {me.data.isAdmin && (
              <NavLink to="/admin" className={nav}>
                Admin
              </NavLink>
            )}
            <NavLink to="/account" className={nav}>
              Account
            </NavLink>
          </nav>
          <div className="ml-auto flex items-center gap-2 text-sm text-muted-foreground">
            {me.data.name}
            <Button variant="ghost" size="icon" aria-label="Sign out" title="Sign out" onClick={() => logout.mutate()}>
              <LogOut aria-hidden />
            </Button>
          </div>
        </div>
      </header>
      <main className="mx-auto flex max-w-5xl flex-col gap-6 px-4 py-8">
        <Problem />
        <Routes>
          <Route path="/" element={<AppsPage />} />
          <Route path="/new" element={<NewApp />} />
          <Route path="/apps/:id" element={<AppPage />} />
          <Route path="/deployments/:id" element={<DeploymentPage />} />
          <Route path="/account" element={<Account />} />
          <Route path="/admin" element={<Admin me={me.data} />} />
          <Route path="*" element={<p>There is nothing here.</p>} />
        </Routes>
      </main>
    </>
  )
}
