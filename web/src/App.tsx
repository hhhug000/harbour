import { useQuery } from "@tanstack/react-query"
import { useEffect } from "react"
import { Navigate, Route, Routes, useLocation, useSearchParams } from "react-router"

import { Empty, ErrorText } from "@/components/common"
import { Shell } from "@/components/shell"
import { Button } from "@/components/ui/button"
import { api, ApiError, type User } from "@/lib/api"
import { Account } from "@/pages/account"
import { ApproveCommand, keepCommandRequest, savedCommandRequest } from "@/pages/command"
import { Names, People, ProjectOverrides, Servers } from "@/pages/admin"
import { Builds, General, GitHubApp, Limits, Rollouts, ScalingSettings, SignInSettings, StackSettings } from "@/pages/configure"
import { DeploymentPage } from "@/pages/deployment"
import { LogsPage } from "@/pages/logs"
import { NewProject } from "@/pages/new-project"
import { Deployments, Overview, ProjectSettings, Variables } from "@/pages/project"
import { ProjectsPage } from "@/pages/projects"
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
  const { pathname, search } = useLocation()
  const signedOut = me.isError && me.error instanceof ApiError && me.error.status === 401
  useEffect(() => {
    // Signing in leaves this page and comes back to the front page.
    if (signedOut && pathname === "/cli") keepCommandRequest(search)
  }, [signedOut, pathname, search])
  if (me.isPending) return null
  if (me.isError) {
    if (signedOut)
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
  const waiting = pathname === "/cli" ? null : savedCommandRequest()
  if (waiting) return <Navigate to={`/cli${waiting}`} replace />
  return (
    <Shell me={me.data}>
      <Problem />
      <Routes>
        <Route path="/" element={<ProjectsPage me={me.data} />} />
        <Route path="/new" element={<NewProject />} />
        <Route path="/projects/:id" element={<Overview />} />
        <Route path="/projects/:id/deployments" element={<Deployments />} />
        <Route path="/projects/:id/deployments/:deployment" element={<DeploymentPage />} />
        <Route path="/projects/:id/logs" element={<LogsPage />} />
        <Route path="/projects/:id/variables" element={<Variables />} />
        <Route path="/projects/:id/settings" element={<ProjectSettings />} />
        <Route path="/cli" element={<ApproveCommand me={me.data} />} />
        <Route path="/account" element={<Account />} />
        {me.data.isAdmin && (
          <Route path="/admin">
            <Route index element={<Navigate to="servers" replace />} />
            <Route path="servers" element={<Servers />} />
            <Route path="projects" element={<ProjectOverrides />} />
            <Route path="people" element={<People me={me.data} />} />
            <Route path="names" element={<Names />} />
            <Route path="general" element={<General />} />
            <Route path="sign-in" element={<SignInSettings />} />
            <Route path="rollouts" element={<Rollouts />} />
            <Route path="builds" element={<Builds />} />
            <Route path="limits" element={<Limits />} />
            <Route path="scaling" element={<ScalingSettings />} />
            <Route path="github" element={<GitHubApp />} />
            <Route path="stack" element={<StackSettings />} />
          </Route>
        )}
        <Route path="*" element={<Empty title="There is nothing here" />} />
      </Routes>
    </Shell>
  )
}
