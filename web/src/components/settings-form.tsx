import { useQuery } from "@tanstack/react-query"
import { ArrowDown, ArrowUp, X } from "lucide-react"
import type { ReactNode } from "react"

import { Field } from "@/components/common"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardDescription, CardTitle } from "@/components/ui/card"
import { Input, Select } from "@/components/ui/input"
import { api, type Node, type Settings, type SourceType } from "@/lib/api"

interface Repo {
  id: number
  fullName: string
  defaultBranch: string
}

export const defaults: Settings = {
  name: "",
  subdomain: "",
  gitUrl: null,
  gitBranch: null,
  githubRepoId: null,
  autoDeploy: true,
  dockerfilePath: "Dockerfile",
  containerPort: 80,
  memoryMb: 512,
  cpuMillis: 1000,
  strategy: "sequential",
  soakSeconds: 300,
  failurePolicy: "rollback",
  healthPath: "/",
  healthTimeout: 60,
  nodeIds: [],
}

interface Props {
  value: Settings
  onChange: (value: Settings) => void
  source: SourceType
  sourcePicker?: ReactNode
  token: string | null
  onToken: (token: string | null) => void
  hasToken?: boolean
}

export function SettingsForm({ value, onChange, source, sourcePicker, token, onToken, hasToken }: Props) {
  const set = <K extends keyof Settings>(key: K, v: Settings[K]) => onChange({ ...value, [key]: v })
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: () => api<Node[]>("GET", "/nodes") })
  const zone = useQuery({ queryKey: ["zone"], queryFn: () => api<{ zone: string }>("GET", "/zone"), staleTime: Infinity })
  const repos = useQuery({
    queryKey: ["repos"],
    queryFn: () => api<Repo[]>("GET", "/github/repos"),
    enabled: source === "github",
    retry: false,
  })
  const number = (key: "containerPort" | "memoryMb" | "cpuMillis" | "soakSeconds" | "healthTimeout", label: string, hint?: string) => (
    <Field label={label} hint={hint}>
      {(id) => <Input id={id} type="number" min={0} required value={value[key]} onChange={(e) => set(key, e.target.valueAsNumber || 0)} />}
    </Field>
  )
  const move = (from: number, to: number) => {
    const ids = [...value.nodeIds]
    ids.splice(to, 0, ...ids.splice(from, 1))
    set("nodeIds", ids)
  }
  const unused = nodes.data?.filter((n) => !value.nodeIds.includes(n.id)) ?? []

  return (
    <>
      <Card>
        <CardTitle>App</CardTitle>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Name">{(id) => <Input id={id} required value={value.name} onChange={(e) => set("name", e.target.value)} />}</Field>
          <Field label="Address" hint={`${value.subdomain || "name"}.${zone.data?.zone ?? ""}`}>
            {(id) => <Input id={id} required value={value.subdomain} onChange={(e) => set("subdomain", e.target.value.toLowerCase())} />}
          </Field>
        </div>
      </Card>

      <Card>
        <CardTitle>Source</CardTitle>
        {sourcePicker}
        <div className="grid gap-4 sm:grid-cols-2">
          {source === "github" && (
            <Field label="Repository" hint={repos.error ? repos.error.message : undefined}>
              {(id) => (
                <Select
                  id={id}
                  required
                  value={value.githubRepoId ?? ""}
                  onChange={(e) => {
                    const repo = repos.data?.find((r) => r.id === Number(e.target.value))
                    onChange({ ...value, githubRepoId: repo?.id ?? null, gitBranch: repo?.defaultBranch ?? null })
                  }}
                >
                  <option value="">{repos.isFetching ? "Loading…" : "Choose a repository"}</option>
                  {repos.data?.map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.fullName}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          )}
          {source === "git" && (
            <>
              <Field label="Repository URL">
                {(id) => (
                  <Input
                    id={id}
                    type="url"
                    required
                    placeholder="https://example.com/team/app.git"
                    value={value.gitUrl ?? ""}
                    onChange={(e) => set("gitUrl", e.target.value)}
                  />
                )}
              </Field>
              <Field label="Access token" hint="Only needed for private repositories. Stored encrypted.">
                {(id) => (
                  <Input
                    id={id}
                    type="password"
                    autoComplete="off"
                    placeholder={hasToken ? "Saved. Type to replace it" : ""}
                    value={token ?? ""}
                    onChange={(e) => onToken(e.target.value || null)}
                  />
                )}
              </Field>
            </>
          )}
          {source !== "zip" && (
            <Field label="Branch" hint={source === "git" ? "Leave empty for the default branch." : undefined}>
              {(id) => (
                <Input id={id} required={source === "github"} value={value.gitBranch ?? ""} onChange={(e) => set("gitBranch", e.target.value || null)} />
              )}
            </Field>
          )}
          <Field label="Dockerfile" hint="Without one, a folder with index.html is served as a static site.">
            {(id) => <Input id={id} required value={value.dockerfilePath} onChange={(e) => set("dockerfilePath", e.target.value)} />}
          </Field>
        </div>
        {source === "github" && (
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={value.autoDeploy} onChange={(e) => set("autoDeploy", e.target.checked)} />
            Deploy when this branch is pushed
          </label>
        )}
        {source === "zip" && <CardDescription>You upload the ZIP file on the app's page.</CardDescription>}
      </Card>

      <Card>
        <CardTitle>Servers and rollout</CardTitle>
        <ol className="flex flex-col gap-2">
          {value.nodeIds.map((nodeId, i) => {
            const node = nodes.data?.find((n) => n.id === nodeId)
            return (
              <li key={nodeId} className="flex items-center gap-2 rounded-md border px-3 py-1.5 text-sm">
                <span className="text-muted-foreground">{i + 1}.</span>
                {node?.name ?? "Unknown server"}
                {node && !node.online && <Badge variant="bad">Offline</Badge>}
                <span className="ml-auto flex">
                  <Button type="button" variant="ghost" size="icon" aria-label="Move up" disabled={i === 0} onClick={() => move(i, i - 1)}>
                    <ArrowUp aria-hidden />
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label="Move down"
                    disabled={i === value.nodeIds.length - 1}
                    onClick={() => move(i, i + 1)}
                  >
                    <ArrowDown aria-hidden />
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label="Remove"
                    onClick={() => set("nodeIds", value.nodeIds.filter((n) => n !== nodeId))}
                  >
                    <X aria-hidden />
                  </Button>
                </span>
              </li>
            )
          })}
        </ol>
        {unused.length > 0 && (
          <div className="flex flex-wrap gap-2">
            {unused.map((n) => (
              <Button key={n.id} type="button" variant="outline" size="sm" onClick={() => set("nodeIds", [...value.nodeIds, n.id])}>
                Add {n.name}
              </Button>
            ))}
          </div>
        )}
        {nodes.data?.length === 0 && <CardDescription>There are no servers yet. An administrator can add them.</CardDescription>}
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Strategy">
            {(id) => (
              <Select id={id} value={value.strategy} onChange={(e) => set("strategy", e.target.value as Settings["strategy"])}>
                <option value="sequential">One server after another</option>
                <option value="canary">Canary: watch the first server, then the rest</option>
              </Select>
            )}
          </Field>
          <Field label="If a server fails">
            {(id) => (
              <Select id={id} value={value.failurePolicy} onChange={(e) => set("failurePolicy", e.target.value as Settings["failurePolicy"])}>
                <option value="rollback">Roll every server back</option>
                <option value="abort">Stop and leave finished servers updated</option>
              </Select>
            )}
          </Field>
          {value.strategy === "canary" && number("soakSeconds", "Watch the canary for (seconds)")}
          <Field label="Health check path" hint="Must answer with a status below 400.">
            {(id) => <Input id={id} required value={value.healthPath} onChange={(e) => set("healthPath", e.target.value)} />}
          </Field>
          {number("healthTimeout", "Healthy within (seconds)")}
          {number("containerPort", "Container port", "The port your app listens on.")}
          {number("memoryMb", "Memory limit (MB)")}
          {number("cpuMillis", "CPU limit (1000 = one core)")}
        </div>
      </Card>
    </>
  )
}
