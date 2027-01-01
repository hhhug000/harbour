import { useQuery } from "@tanstack/react-query"
import { useState } from "react"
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
  cli: boolean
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

      <CommandLine />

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
        <CardHeader title="Where you are signed in" />
        <ul className={`mt-5 ${list}`}>
          {sessions.data?.map((s) => (
            <li key={s.id}>
              <span className="min-w-0 flex-1 basis-60 truncate" title={s.userAgent ?? undefined}>
                {s.cli ? `Harbour command${s.userAgent ? ` on ${s.userAgent}` : ""}` : browserName(s.userAgent)}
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

const downloads = [
  ["Windows", "harbour-windows-amd64.exe"],
  ["Windows on ARM", "harbour-windows-arm64.exe"],
]

function CommandLine() {
  return (
    <Card>
      <CardHeader title="Command line" description="Deploy the folder you are in from a terminal, without git or a ZIP file." />
      <CardBody>
        <Command label="Install it on Linux or macOS">{`curl -fsSL ${window.location.origin}/cli/install.sh | sh`}</Command>
        <Command label="Sign in">{`harbour login ${window.location.origin}`}</Command>
        <Command label="Deploy, from your project's folder">harbour deploy</Command>
        <p className="text-sm text-muted-foreground">
          On Windows, download{" "}
          {downloads.map(([name, file], i) => (
            <span key={file}>
              {i > 0 && " or "}
              <a className="text-link hover:underline" href={`/cli/download/${file}`}>
                {name}
              </a>
            </span>
          ))}
          , rename it to harbour.exe and put it in a folder on your PATH.
        </p>
      </CardBody>
    </Card>
  )
}

function Command({ label, children }: { label: string; children: string }) {
  const [copied, setCopied] = useState(false)
  return (
    <div className="space-y-2">
      <p className="text-sm font-medium">{label}</p>
      <div className="flex items-center gap-2 rounded-md border bg-tint py-1 pr-1 pl-3">
        <code className="min-w-0 flex-1 overflow-x-auto py-1 font-mono text-[13px] whitespace-nowrap">{children}</code>
        <Button
          variant="ghost"
          size="sm"
          aria-label={`Copy: ${label}`}
          onClick={() =>
            navigator.clipboard.writeText(children).then(() => {
              setCopied(true)
              setTimeout(() => setCopied(false), 2000)
            })
          }
        >
          {copied ? "Copied" : "Copy"}
        </Button>
      </div>
    </div>
  )
}

function browserName(agent: string | null) {
  if (!agent) return "Unknown browser"
  const browser = /Firefox/.test(agent) ? "Firefox" : /Edg\//.test(agent) ? "Edge" : /Chrome/.test(agent) ? "Chrome" : /Safari/.test(agent) ? "Safari" : null
  const system = /Android/.test(agent) ? "Android" : /iPhone|iPad/.test(agent) ? "iOS" : /Windows/.test(agent) ? "Windows" : /Mac OS/.test(agent) ? "macOS" : /Linux/.test(agent) ? "Linux" : null
  return browser && system ? `${browser} on ${system}` : agent
}
