import { useQuery } from "@tanstack/react-query"
import { Link } from "react-router"

import { Field } from "@/components/common"
import { Card, CardBody, CardHeader } from "@/components/ui/card"
import { Input, Select } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { api, type Settings, type SourceType } from "@/lib/api"

export interface Repo {
  id: number
  fullName: string
  defaultBranch: string
  private: boolean
}

export const useRepos = (enabled: boolean) =>
  useQuery({ queryKey: ["repos"], queryFn: () => api<Repo[]>("GET", "/github/repos"), enabled, retry: false })

export const defaults: Settings = {
  name: "",
  subdomain: "",
  gitUrl: null,
  gitBranch: null,
  githubRepoId: null,
  autoDeploy: true,
  dockerfilePath: "",
  folder: "",
  startCommand: "",
  containerPort: 0,
  healthPath: "",
  multiServer: true,
}

interface PartProps {
  value: Settings
  onChange: (value: Settings) => void
}

export function AddressInput({ id, value, onChange }: { id: string; value: string; onChange: (subdomain: string) => void }) {
  const zone = useQuery({ queryKey: ["zone"], queryFn: () => api<{ zone: string }>("GET", "/zone") })
  return (
    <div className="flex rounded-md border border-input bg-card focus-within:ring-[3px] focus-within:ring-ring/50">
      <Input
        id={id}
        required
        spellCheck={false}
        autoCapitalize="none"
        autoComplete="off"
        className="border-0 focus-visible:ring-0"
        value={value}
        onChange={(e) => onChange(e.target.value.toLowerCase())}
      />
      <span className="flex max-w-[60%] items-center rounded-r-md border-l bg-muted px-3 text-sm text-muted-foreground">
        <span className="truncate">.{zone.data?.zone}</span>
      </span>
    </div>
  )
}

export function BranchField({ value, onChange, source }: PartProps & { source: SourceType }) {
  return (
    <Field label="Branch" hint={source === "git" ? "Leave empty for the default branch." : undefined}>
      {(id) => (
        <Input id={id} required={source === "github"} value={value.gitBranch ?? ""} onChange={(e) => onChange({ ...value, gitBranch: e.target.value || null })} />
      )}
    </Field>
  )
}

/** Harbour works out whatever is left empty. */
export function BuildFields({ value, onChange }: PartProps) {
  const text = (key: "folder" | "startCommand" | "dockerfilePath" | "healthPath", label: string, hint: string) => (
    <Field label={label} hint={hint}>
      {(id) => (
        <Input
          id={id}
          placeholder="Automatic"
          spellCheck={false}
          autoCapitalize="none"
          autoComplete="off"
          value={value[key]}
          onChange={(e) => onChange({ ...value, [key]: e.target.value })}
        />
      )}
    </Field>
  )
  return (
    <>
      {text("folder", "Folder", "Where the project is, if not at the top.")}
      {text("startCommand", "Start command", "Such as npm start. Not used with a Dockerfile.")}
      {text("dockerfilePath", "Dockerfile", "Only if yours has another name or place.")}
      <Field label="Port" hint="The port your app listens on.">
        {(id) => (
          <Input
            id={id}
            type="number"
            min={1}
            max={65535}
            placeholder="Automatic"
            value={value.containerPort || ""}
            onChange={(e) => onChange({ ...value, containerPort: e.target.valueAsNumber || 0 })}
          />
        )}
      </Field>
      {text("healthPath", "Health check path", "A new version goes live once this answers without an error.")}
    </>
  )
}

export function AutoDeploySwitch({ value, onChange }: PartProps) {
  return <Switch label="Deploy when this branch is pushed" checked={value.autoDeploy} onCheckedChange={(autoDeploy) => onChange({ ...value, autoDeploy })} />
}

export function MultiServerSwitch({ value, onChange }: PartProps) {
  return (
    <Switch
      label="Can run on multiple servers"
      hint="Turn this off if your app keeps data in memory or must only run once."
      checked={value.multiServer}
      onCheckedChange={(multiServer) => onChange({ ...value, multiServer })}
    />
  )
}

interface Props {
  value: Settings
  onChange: (value: Settings) => void
  source: SourceType
  token: string | null
  onToken: (token: string | null) => void
  hasToken?: boolean
}

export function ProjectForm({ value, onChange, source, token, onToken, hasToken }: Props) {
  const set = <K extends keyof Settings>(key: K, v: Settings[K]) => onChange({ ...value, [key]: v })
  const repos = useRepos(source === "github")
  return (
    <>
      <Card>
        <CardHeader title="Project" />
        <CardBody className="grid sm:grid-cols-2">
          <Field label="Name">{(id) => <Input id={id} required value={value.name} onChange={(e) => set("name", e.target.value)} />}</Field>
          <Field label="Address">
            {(id) => <AddressInput id={id} value={value.subdomain} onChange={(v) => set("subdomain", v)} />}
          </Field>
        </CardBody>
      </Card>

      <Card>
        <CardHeader title="Source" />
        <CardBody>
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
            {source !== "zip" && <BranchField value={value} onChange={onChange} source={source} />}
            <BuildFields value={value} onChange={onChange} />
          </div>
          {source === "github" && <AutoDeploySwitch value={value} onChange={onChange} />}
        </CardBody>
      </Card>

      <Card>
        <CardHeader title="Scaling" />
        <CardBody>
          <MultiServerSwitch value={value} onChange={onChange} />
        </CardBody>
      </Card>
    </>
  )
}
