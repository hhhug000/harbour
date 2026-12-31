import { useQuery } from "@tanstack/react-query"

import { ErrorText, PageTitle, useAction } from "@/components/common"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardDescription, CardTitle } from "@/components/ui/card"
import { api, when } from "@/lib/api"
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
interface GitHub {
  configured: boolean
  login: string | null
  installUrl?: string
}

const visit = ({ url }: { url: string }) => window.location.assign(url)

export function Account() {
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
    <>
      <PageTitle>Account</PageTitle>
      <Card>
        <CardTitle>GitHub repositories</CardTitle>
        {github.data && !github.data.configured && <CardDescription>GitHub is not set up on this Harbour.</CardDescription>}
        {github.data?.configured && !github.data.login && (
          <>
            <CardDescription>Link GitHub to deploy your repositories and have pushes deploy by themselves.</CardDescription>
            <Button className="self-start" disabled={linkGitHub.isPending} onClick={() => linkGitHub.mutate()}>
              Link GitHub
            </Button>
          </>
        )}
        {github.data?.login && (
          <>
            <CardDescription>
              Linked to {github.data.login}. Apps from GitHub cannot deploy while it is unlinked; linking the same account again restores them.
            </CardDescription>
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
          </>
        )}
        <ErrorText error={github.error ?? linkGitHub.error ?? unlinkGitHub.error} />
      </Card>

      <Card>
        <CardTitle>Ways to sign in</CardTitle>
        <ul className="flex flex-col divide-y">
          {identities.data?.map((i) => (
            <li key={i.id} className="flex flex-wrap items-center gap-3 py-2 text-sm">
              <span className="font-medium">{name(i.provider)}</span>
              <span className="text-muted-foreground">{i.email}</span>
              <Button
                className="ml-auto"
                variant="outline"
                size="sm"
                disabled={identities.data.length === 1 || unlink.isPending}
                onClick={() => unlink.mutate(i.id)}
              >
                Remove
              </Button>
            </li>
          ))}
        </ul>
        <div className="flex flex-wrap gap-2 empty:hidden">
          {providers.data
            ?.filter((p) => !identities.data?.some((i) => i.provider === p.key))
            .map((p) => (
              <Button key={p.key} variant="outline" size="sm" disabled={link.isPending} onClick={() => link.mutate(p.key)}>
                Add {p.name}
              </Button>
            ))}
        </div>
        <ErrorText error={identities.error ?? link.error ?? unlink.error} />
      </Card>

      <Card>
        <CardTitle>Signed-in browsers</CardTitle>
        <ul className="flex flex-col divide-y">
          {sessions.data?.map((s) => (
            <li key={s.id} className="flex flex-wrap items-center gap-3 py-2 text-sm">
              <span className="min-w-0 flex-1 basis-60 truncate" title={s.userAgent ?? undefined}>
                {s.userAgent ?? "Unknown browser"}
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
        <ErrorText error={sessions.error ?? revoke.error} />
      </Card>
    </>
  )
}
