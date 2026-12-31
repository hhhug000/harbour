import { useQuery } from "@tanstack/react-query"
import { Navigate, Route, Routes, useSearchParams } from "react-router"

import { Empty, ErrorText } from "@/components/common"
import { Shell } from "@/components/shell"
import { Button } from "@/components/ui/button"
import { api, ApiError, type User } from "@/lib/api"
import { Account } from "@/pages/account"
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
