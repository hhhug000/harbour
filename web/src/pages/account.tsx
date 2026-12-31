import { useQuery } from "@tanstack/react-query"
import { Navigate, useLocation } from "react-router"

import { ErrorText, list, PageTitle, useAction } from "@/components/common"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardBody, CardHeader } from "@/components/ui/card"
import { api, type GitHub, when } from "@/lib/api"
import { savedDraft } from "@/lib/draft"
import type { Provider } from "@/pages/sign-in"

interface Identity {
  id: string
  provider: string
  email: string | null
  lastLoginAt: string | null
}
interface Session {
  id: string
  userAgent: string | null
  ip: string | null
  lastSeenAt: string
  current: boolean
}
const visit = ({ url }: { url: string }) => window.location.assign(url)

export function Account() {
  const { search } = useLocation()
  // GitHub always returns here; whoever was setting up a project goes on there.
  if (savedDraft()) return <Navigate to={`/new${search || "?step=code"}`} replace />
  return <AccountPage />
}

function AccountPage() {
  const providers = useQuery({ queryKey: ["providers"], queryFn: () => api<Provider[]>("GET", "/auth/providers") })
  const identities = useQuery({ queryKey: ["identities"], queryFn: () => api<Identity[]>("GET", "/identities") })
  const sessions = useQuery({ queryKey: ["sessions"], queryFn: () => api<Session[]>("GET", "/sessions") })
  const github = useQuery({ queryKey: ["github"], queryFn: () => api<GitHub>("GET", "/github") })
  const link = useAction((key: string) => api<{ url: string }>("POST", `/identities/link/${key}`), visit)
  const unlink = useAction((id: string) => api("DELETE", `/identities/${id}`))
  const revoke = useAction((id: string) => api("DELETE", `/sessions/${id}`))
  const linkGitHub = useAction(() => api<{ url: string }>("POST", "/github/link"), visit)
  const unlinkGitHub = useAction(() => api("DELETE", "/github"))
  const name = (key: string) => providers.data?.find((p) => p.key === key)?.name ?? key

  return (
    <div className="flex max-w-4xl flex-col gap-6">
      <PageTitle>Account</PageTitle>
      <Card>
        <CardHeader
          title="GitHub repositories"
          description={
            !github.data?.configured
              ? "GitHub is not set up on this Harbour."
              : github.data.login
                ? `Linked to ${github.data.login}. Projects from GitHub cannot deploy while it is unlinked; linking the same account again restores them.`
                : "Link GitHub to deploy your repositories and have pushes deploy by themselves."
          }
        />
        <CardBody>
          {github.data?.configured && !github.data.login && (
            <Button className="self-start" disabled={linkGitHub.isPending} onClick={() => linkGitHub.mutate()}>
              Link GitHub
            </Button>
          )}
          {github.data?.login && (
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" asChild>
                <a href={github.data.installUrl} target="_blank" rel="noreferrer">
                  Choose repositories
                </a>
              </Button>
              <Button variant="outline" disabled={unlinkGitHub.isPending} onClick={() => unlinkGitHub.mutate()}>
                Unlink
              </Button>
            </div>
          )}
          <ErrorText error={github.error ?? linkGitHub.error ?? unlinkGitHub.error} />
        </CardBody>
      </Card>

      <Card>
        <CardHeader
          title="Ways to sign in"
          action={
            <div className="flex flex-wrap gap-2 empty:hidden">
              {providers.data
                ?.filter((p) => !identities.data?.some((i) => i.provider === p.key))
                .map((p) => (
                  <Button key={p.key} variant="outline" size="sm" disabled={link.isPending} onClick={() => link.mutate(p.key)}>
                    Add {p.name}
                  </Button>
                ))}
            </div>
          }
        />
        <ul className={`mt-5 ${list}`}>
          {identities.data?.map((i) => (
            <li key={i.id}>
              <span className="font-medium">{name(i.provider)}</span>
              <span className="min-w-0 flex-1 truncate text-muted-foreground">{i.email}</span>
              {identities.data.length > 1 && (
                <Button variant="outline" size="sm" disabled={unlink.isPending} onClick={() => unlink.mutate(i.id)}>
                  Remove
                </Button>
              )}
            </li>
          ))}
        </ul>
        <div className="px-6 pb-4 empty:hidden">
          <ErrorText error={identities.error ?? link.error ?? unlink.error} />
        </div>
      </Card>

      <Card>
        <CardHeader title="Signed-in browsers" />
        <ul className={`mt-5 ${list}`}>
          {sessions.data?.map((s) => (
            <li key={s.id}>
              <span className="min-w-0 flex-1 basis-60 truncate" title={s.userAgent ?? undefined}>
                {browserName(s.userAgent)}
              </span>
              <span className="text-muted-foreground">
                {s.ip} · {when(s.lastSeenAt)}
              </span>
              {s.current ? (
                <Badge>This browser</Badge>
              ) : (
                <Button variant="outline" size="sm" disabled={revoke.isPending} onClick={() => revoke.mutate(s.id)}>
                  Sign out
                </Button>
              )}
            </li>
          ))}
        </ul>
        <div className="px-6 pb-4 empty:hidden">
          <ErrorText error={sessions.error ?? revoke.error} />
        </div>
      </Card>
    </div>
  )
}

function browserName(agent: string | null) {
  if (!agent) return "Unknown browser"
  const browser = /Firefox/.test(agent) ? "Firefox" : /Edg\//.test(agent) ? "Edge" : /Chrome/.test(agent) ? "Chrome" : /Safari/.test(agent) ? "Safari" : null
  const system = /Android/.test(agent) ? "Android" : /iPhone|iPad/.test(agent) ? "iOS" : /Windows/.test(agent) ? "Windows" : /Mac OS/.test(agent) ? "macOS" : /Linux/.test(agent) ? "Linux" : null
  return browser && system ? `${browser} on ${system}` : agent
}
