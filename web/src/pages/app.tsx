import { useQuery } from "@tanstack/react-query"
import { ExternalLink, Rocket, Upload } from "lucide-react"
import { useRef, useState } from "react"
import { Link, useNavigate, useParams } from "react-router"

import { ErrorText, Field, PageTitle, Status, useAction } from "@/components/common"
import { SettingsForm } from "@/components/settings-form"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardDescription, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { api, type App, type Deployment, type Settings, when } from "@/lib/api"

export function AppPage() {
  const { id } = useParams()
  const navigate = useNavigate()
  const file = useRef<HTMLInputElement>(null)
  const app = useQuery({ queryKey: ["app", id], queryFn: () => api<App>("GET", `/apps/${id}`), refetchInterval: 5000 })
  const deployments = useQuery({
    queryKey: ["deployments", id],
    queryFn: () => api<Deployment[]>("GET", `/apps/${id}/deployments`),
    refetchInterval: 5000,
  })
  const follow = (d: { id: string }) => navigate(`/deployments/${d.id}`)
  const deploy = useAction(() => api<{ id: string }>("POST", `/apps/${id}/deploy`), follow)
  const upload = useAction((zip: File) => api<{ id: string }>("POST", `/apps/${id}/upload`, zip), follow)
  const redeploy = useAction((from: string) => api<{ id: string }>("POST", `/deployments/${from}/redeploy`), follow)
  const remove = useAction(() => api<{ id: string }>("DELETE", `/apps/${id}`), follow)

  if (app.isError) return <ErrorText error={app.error} />
  if (!app.data) return null
  const a = app.data

  return (
    <>
      <PageTitle
        action={
          a.sourceType === "zip" ? (
            <>
              <input
                ref={file}
                type="file"
                accept=".zip,application/zip"
                hidden
                onChange={(e) => {
                  const zip = e.target.files?.[0]
                  if (zip) upload.mutate(zip)
                  e.target.value = ""
                }}
              />
              <Button disabled={upload.isPending || a.deleting} onClick={() => file.current?.click()}>
                <Upload aria-hidden /> {upload.isPending ? "Uploading…" : "Upload ZIP and deploy"}
              </Button>
            </>
          ) : (
            <Button disabled={deploy.isPending || a.deleting} onClick={() => deploy.mutate()}>
              <Rocket aria-hidden /> Deploy
            </Button>
          )
        }
      >
        {a.name}
      </PageTitle>
      <a href={a.url} target="_blank" rel="noreferrer" className="-mt-4 flex items-center gap-1 self-start text-sm text-muted-foreground hover:underline">
        {a.hostname} <ExternalLink className="size-3" aria-hidden />
      </a>
      <ErrorText error={deploy.error ?? upload.error ?? redeploy.error ?? remove.error} />

      <Card>
        <CardTitle>Running now</CardTitle>
        {a.live.length === 0 ? (
          <CardDescription>Not running on any server.</CardDescription>
        ) : (
          <ul className="flex flex-wrap gap-2">
            {a.live.map((l) => (
              <li key={l.nodeId}>
                <Badge variant="good">
                  {l.nodeName}: #{l.number}
                </Badge>
              </li>
            ))}
          </ul>
        )}
      </Card>

      <Card>
        <CardTitle>Deployments</CardTitle>
        {deployments.data?.length === 0 && <CardDescription>None yet.</CardDescription>}
        <ul className="flex flex-col divide-y empty:hidden">
          {deployments.data?.map((d) => (
            <li key={d.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-sm">
              <Link to={`/deployments/${d.id}`} className="font-medium hover:underline">
                #{d.number}
              </Link>
              <Status value={d.status} />
              <span className="min-w-0 flex-1 truncate text-muted-foreground">
                {d.commitSha ? `${d.commitSha.slice(0, 7)} ${d.commitMessage ?? ""}` : d.trigger === "upload" ? "ZIP upload" : ""}
              </span>
              <span className="text-muted-foreground">{when(d.createdAt)}</span>
              {d.imageDigest && d.finishedAt && !a.live.some((l) => l.deploymentId === d.id) && (
                <Button variant="outline" size="sm" disabled={redeploy.isPending || a.deleting} onClick={() => redeploy.mutate(d.id)}>
                  Run this version
                </Button>
              )}
            </li>
          ))}
        </ul>
      </Card>

      <Environment id={a.id} />
      <EditSettings key={a.id} app={a} />

      <Card>
        <CardTitle>Delete app</CardTitle>
        <CardDescription>Stops it on every server and removes its deployments and settings.</CardDescription>
        <Button
          variant="destructive"
          className="self-start"
          disabled={remove.isPending}
          onClick={() => window.confirm(`Delete ${a.name}? This cannot be undone.`) && remove.mutate()}
        >
          {a.deleting ? "Try deleting again" : "Delete app"}
        </Button>
      </Card>
    </>
  )
}

function Environment({ id }: { id: string }) {
  const [name, setName] = useState("")
  const [value, setValue] = useState("")
  const names = useQuery({ queryKey: ["env", id], queryFn: () => api<string[]>("GET", `/apps/${id}/env`) })
  const change = useAction(
    (body: { set?: Record<string, string>; remove?: string[] }) => api("PATCH", `/apps/${id}/env`, body),
    () => {
      setName("")
      setValue("")
    },
  )
  return (
    <Card>
      <CardTitle>Environment variables</CardTitle>
      <CardDescription>Stored encrypted and never shown again. Changes apply from the next deployment.</CardDescription>
      <ul className="flex flex-col divide-y empty:hidden">
        {names.data?.map((n) => (
          <li key={n} className="flex items-center justify-between gap-2 py-1.5 font-mono text-sm break-all">
            {n}
            <Button variant="ghost" size="sm" onClick={() => change.mutate({ remove: [n] })}>
              Remove
            </Button>
          </li>
        ))}
      </ul>
      <form
        className="grid items-end gap-3 sm:grid-cols-[1fr_2fr_auto]"
        onSubmit={(e) => {
          e.preventDefault()
          change.mutate({ set: { [name]: value } })
        }}
      >
        <Field label="Name">{(fid) => <Input id={fid} required value={name} onChange={(e) => setName(e.target.value)} />}</Field>
        <Field label="Value">
          {(fid) => <Input id={fid} type="password" autoComplete="off" value={value} onChange={(e) => setValue(e.target.value)} />}
        </Field>
        <Button variant="outline" disabled={change.isPending}>
          Save variable
        </Button>
      </form>
      <ErrorText error={change.error} />
    </Card>
  )
}

function EditSettings({ app }: { app: App }) {
  const [value, setValue] = useState<Settings>(app)
  const [token, setToken] = useState<string | null>(null)
  const save = useAction(
    () => api("PUT", `/apps/${app.id}`, { ...value, gitToken: token }),
    () => setToken(null),
  )
  return (
    <details className="group rounded-xl border">
      <summary className="cursor-pointer px-6 py-4 font-semibold">Settings</summary>
      <form
        className="flex flex-col gap-6 border-t p-4 sm:p-6"
        onSubmit={(e) => {
          e.preventDefault()
          save.mutate()
        }}
      >
        <SettingsForm value={value} onChange={setValue} source={app.sourceType} token={token} onToken={setToken} hasToken={app.hasGitToken} />
        <ErrorText error={save.error} />
        <div className="flex items-center gap-3">
          <Button disabled={save.isPending}>Save settings</Button>
          {save.isSuccess && <span className="text-sm text-muted-foreground">Saved. Applies from the next deployment.</span>}
        </div>
      </form>
    </details>
  )
}
