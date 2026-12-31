import { useQuery } from "@tanstack/react-query"
import type { ReactNode } from "react"
import { Link } from "react-router"

import { Field } from "@/components/common"
import { Card, CardBody, CardHeader } from "@/components/ui/card"
import { Input, Select } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { api, type Settings, type SourceType } from "@/lib/api"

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
  healthPath: "/",
  multiServer: true,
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

export function ProjectForm({ value, onChange, source, sourcePicker, token, onToken, hasToken }: Props) {
  const set = <K extends keyof Settings>(key: K, v: Settings[K]) => onChange({ ...value, [key]: v })
  const zone = useQuery({ queryKey: ["zone"], queryFn: () => api<{ zone: string }>("GET", "/zone") })
  const repos = useQuery({
    queryKey: ["repos"],
    queryFn: () => api<Repo[]>("GET", "/github/repos"),
    enabled: source === "github",
    retry: false,
  })
  return (
    <>
      <Card>
        <CardHeader title="Project" />
        <CardBody className="grid sm:grid-cols-2">
          <Field label="Name">{(id) => <Input id={id} required value={value.name} onChange={(e) => set("name", e.target.value)} />}</Field>
          <Field label="Address">
            {(id) => (
              <div className="flex rounded-md border border-input bg-card focus-within:ring-[3px] focus-within:ring-ring/50">
                <Input
                  id={id}
                  required
                  className="border-0 focus-visible:ring-0"
                  value={value.subdomain}
                  onChange={(e) => set("subdomain", e.target.value.toLowerCase())}
                />
                <span className="flex max-w-[60%] items-center border-l bg-muted px-3 text-sm text-muted-foreground">
                  <span className="truncate">.{zone.data?.zone}</span>
                </span>
              </div>
            )}
          </Field>
        </CardBody>
      </Card>

      <Card>
        <CardHeader title="Source" />
        <CardBody>
          {sourcePicker}
          <div className="grid gap-5 sm:grid-cols-2">
            {source === "github" && (
              <Field
                label="Repository"
                hint={
                  repos.error && (
                    <>
                      {repos.error.message}.{" "}
                      <Link to="/account" className="underline">
                        Open Account
                      </Link>
                    </>
                  )
                }
              >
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
                <Field label="Access token" hint="Only for private repositories. Stored encrypted.">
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
            <Field label="Port" hint="The port your app listens on.">
              {(id) => (
                <Input
                  id={id}
                  type="number"
                  min={1}
                  max={65535}
                  required
                  value={value.containerPort || ""}
                  onChange={(e) => set("containerPort", e.target.valueAsNumber || 0)}
                />
              )}
            </Field>
            <Field label="Health check path" hint="A new version goes live once this answers with a status below 400.">
              {(id) => <Input id={id} required value={value.healthPath} onChange={(e) => set("healthPath", e.target.value)} />}
            </Field>
          </div>
          {source === "github" && (
            <Switch label="Deploy when this branch is pushed" checked={value.autoDeploy} onCheckedChange={(on) => set("autoDeploy", on)} />
          )}
        </CardBody>
      </Card>

      <Card>
        <CardHeader title="Scaling" />
        <CardBody>
          <Switch
            label="Can run on multiple servers"
            hint="It starts as one copy, and Harbour adds more on other servers when it gets busy. Turn this off if your app keeps data in memory or must only run once: it then gets more CPU and memory instead."
            checked={value.multiServer}
            onCheckedChange={(on) => set("multiServer", on)}
          />
        </CardBody>
      </Card>
    </>
  )
}
