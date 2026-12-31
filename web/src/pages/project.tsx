import { useQuery } from "@tanstack/react-query"
import { ExternalLink, Rocket, Upload } from "lucide-react"
import { useRef, useState } from "react"
import { Link, useNavigate, useParams } from "react-router"

import { Dot, ErrorText, Field, list, PageTitle, Status, useAction } from "@/components/common"
import { ProjectForm } from "@/components/project-form"
import { Scaling } from "@/components/scaling"
import { Button } from "@/components/ui/button"
import { Card, CardBody, CardFooter, CardHeader } from "@/components/ui/card"
import { Confirm } from "@/components/ui/confirm"
import { Input } from "@/components/ui/input"
import { ago, api, type App, type Deployment, duration, type Settings, when } from "@/lib/api"
import { sourceLabel } from "@/pages/projects"

function useApp() {
  const { id = "" } = useParams()
  return useQuery({ queryKey: ["app", id], queryFn: () => api<App>("GET", `/apps/${id}`), refetchInterval: 5000 })
}

function useFollow(app: string) {
  const navigate = useNavigate()
  return (d: { id: string }) => navigate(`/projects/${app}/deployments/${d.id}`)
}

function DeployButton({ app: a }: { app: App }) {
  const file = useRef<HTMLInputElement>(null)
  const follow = useFollow(a.id)
  const deploy = useAction(() => api<{ id: string }>("POST", `/apps/${a.id}/deploy`), follow)
  const upload = useAction((zip: File) => api<{ id: string }>("POST", `/apps/${a.id}/upload`, zip), follow)
  return (
    <>
      {a.sourceType === "zip" ? (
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
            <Upload aria-hidden /> {upload.isPending ? "Uploading…" : "Upload ZIP"}
          </Button>
        </>
      ) : (
        <Button disabled={deploy.isPending || a.deleting} onClick={() => deploy.mutate()}>
          <Rocket aria-hidden /> Deploy
        </Button>
      )}
      <ErrorText error={deploy.error ?? upload.error} />
    </>
  )
}

const VisitButton = ({ app }: { app: App }) => (
  <Button variant="outline" asChild>
    <a href={app.url} target="_blank" rel="noreferrer">
      Visit <ExternalLink aria-hidden />
    </a>
  </Button>
)

export function Overview() {
  const app = useApp()
  if (!app.data) return <ErrorText error={app.error} />
  const a = app.data
  const versions = [...new Set(a.live.map((l) => l.number))].sort((x, y) => y - x)
  const facts: [string, React.ReactNode][] = [
    [
      "Address",
      <a key="a" href={a.url} target="_blank" rel="noreferrer" className="font-medium break-all hover:underline">
        {a.hostname}
      </a>,
    ],
    ["Status", a.live.length ? <Dot tone="good">Live</Dot> : <Dot tone="neutral">Not running</Dot>],
    ["Version", versions.length ? versions.map((n) => `#${n}`).join(" and ") : "None"],
    ["Running on", a.live.length ? [...new Set(a.live.map((l) => l.nodeName))].join(", ") : "No server"],
    ["Source", a.sourceType === "zip" ? "ZIP upload" : a.sourceType === "git" ? a.gitUrl : `GitHub, branch ${a.gitBranch}`],
    ["Built with", a.last?.framework ?? "Detected when you deploy"],
    ["Owner", a.owner],
  ]
  return (
    <>
      <PageTitle
        action={
          <>
            {a.live.length > 0 && <VisitButton app={a} />}
            <DeployButton app={a} />
          </>
        }
      >
        {a.name}
      </PageTitle>
      {a.deleting && <p className="text-sm text-muted-foreground">This project is being deleted in the background. If one of its servers is offline, Harbour finishes when it is back.</p>}
      <Card>
        <CardHeader title="Production" />
        <dl className="grid gap-x-8 gap-y-5 px-6 py-5 text-sm sm:grid-cols-2 lg:grid-cols-3">
          {facts.map(([label, value]) => (
            <div key={label} className="min-w-0 space-y-1">
              <dt className="text-muted-foreground">{label}</dt>
              <dd className="break-words">{value}</dd>
            </div>
          ))}
        </dl>
        <CardFooter>
          <span>{a.last ? `Last deployment ${ago(a.last.createdAt)}` : "Nothing deployed yet"}</span>
          <Link to="logs" className="font-medium text-foreground hover:underline">
            View logs
          </Link>
        </CardFooter>
      </Card>
      <Scaling app={a.id} />
      <DeploymentList app={a} limit={5} />
    </>
  )
}

export function Deployments() {
  const app = useApp()
  if (!app.data) return <ErrorText error={app.error} />
  return (
    <>
      <PageTitle action={<DeployButton app={app.data} />}>Deployments</PageTitle>
      <DeploymentList app={app.data} />
    </>
  )
}

function DeploymentList({ app: a, limit }: { app: App; limit?: number }) {
  const deployments = useQuery({
    queryKey: ["deployments", a.id],
    queryFn: () => api<Deployment[]>("GET", `/apps/${a.id}/deployments`),
    refetchInterval: 5000,
  })
  const redeploy = useAction((from: string) => api<{ id: string }>("POST", `/deployments/${from}/redeploy`), useFollow(a.id))
  const shown = deployments.data?.slice(0, limit)
  return (
    <Card>
      {limit ? <CardHeader title="Recent deployments" /> : null}
      {shown?.length === 0 && <p className="px-6 py-5 text-sm text-muted-foreground">None yet.</p>}
      <ul className={limit ? `mt-5 ${list}` : `${list} border-t-0`}>
        {shown?.map((d) => {
          const live = a.live.some((l) => l.deploymentId === d.id)
          return (
            <li key={d.id} className="relative transition-colors hover:bg-muted/50">
              <span className="w-12 font-medium">
                <Link to={`/projects/${a.id}/deployments/${d.id}`} className="outline-none after:absolute after:inset-0 focus-visible:underline">
                  #{d.number}
                </Link>
              </span>
              <span className="w-32">
                <Status value={d.status} />
              </span>
              <span className="min-w-32 flex-1 truncate">
                {d.commitSha && <code className="mr-2 text-xs text-muted-foreground">{d.commitSha.slice(0, 7)}</code>}
                {sourceLabel(d)}
              </span>
              {live && <span className="rounded-full border px-2 py-0.5 text-xs font-medium">Live</span>}
              {!live && d.imageDigest && d.finishedAt && (
                <Button className="relative z-10" variant="outline" size="sm" disabled={redeploy.isPending || a.deleting} onClick={() => redeploy.mutate(d.id)}>
                  Run this version
                </Button>
              )}
              <span className="w-14 text-right text-muted-foreground tabular-nums">{duration(d.startedAt, d.finishedAt)}</span>
              <span className="w-24 text-right text-muted-foreground" title={when(d.createdAt)}>
                {ago(d.createdAt)}
              </span>
            </li>
          )
        })}
      </ul>
      {redeploy.error && (
        <CardFooter>
          <ErrorText error={redeploy.error} />
        </CardFooter>
      )}
    </Card>
  )
}

export function Variables() {
  const { id = "" } = useParams()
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
    <>
      <PageTitle description="Stored encrypted and never shown again. Changes apply from the next deployment.">Environment variables</PageTitle>
      <Card>
        <form
          onSubmit={(e) => {
            e.preventDefault()
            change.mutate({ set: { [name]: value } })
          }}
        >
          <CardBody className="grid sm:grid-cols-2">
            <Field label="Name">
              {(fid) => <Input id={fid} required className="font-mono" placeholder="API_KEY" value={name} onChange={(e) => setName(e.target.value)} />}
            </Field>
            <Field label="Value" hint="Saving a name that exists replaces its value.">
              {(fid) => <Input id={fid} type="password" autoComplete="off" value={value} onChange={(e) => setValue(e.target.value)} />}
            </Field>
          </CardBody>
          <CardFooter>
            <ErrorText error={change.error ?? names.error} />
            <Button size="sm" className="ml-auto" disabled={change.isPending}>
              Save variable
            </Button>
          </CardFooter>
        </form>
      </Card>
      {!!names.data?.length && (
        <Card>
          <ul className={`${list} border-t-0`}>
            {names.data.map((n) => (
              <li key={n}>
                <code className="flex-1 break-all">{n}</code>
                <span className="text-muted-foreground" aria-hidden>
                  ••••••••
                </span>
                <Confirm variant="outline" size="sm" title={`Remove ${n}?`} text="Its value cannot be recovered." action="Remove" onConfirm={() => change.mutate({ remove: [n] })}>
                  Remove
                </Confirm>
              </li>
            ))}
          </ul>
        </Card>
      )}
    </>
  )
}

export function ProjectSettings() {
  const app = useApp()
  if (!app.data) return <ErrorText error={app.error} />
  return <EditSettings key={app.data.id} app={app.data} />
}

function EditSettings({ app }: { app: App }) {
  const [value, setValue] = useState<Settings>(app)
  const [token, setToken] = useState<string | null>(null)
  const save = useAction(
    () => api("PUT", `/apps/${app.id}`, { ...value, gitToken: token }),
    () => setToken(null),
  )
  const navigate = useNavigate()
  const remove = useAction(
    () => api("DELETE", `/apps/${app.id}`),
    () => navigate("/"),
  )
  return (
    <div className="flex max-w-4xl flex-col gap-6">
      <PageTitle description="Changes apply from the next deployment.">Settings</PageTitle>
      <form
        className="flex flex-col gap-6"
        onSubmit={(e) => {
          e.preventDefault()
          save.mutate()
        }}
      >
        <ProjectForm value={value} onChange={setValue} source={app.sourceType} token={token} onToken={setToken} hasToken={app.hasGitToken} />
        <ErrorText error={save.error} />
        <div className="flex items-center gap-3">
          <Button disabled={save.isPending}>Save</Button>
          {save.isSuccess && <span className="text-sm text-muted-foreground">Saved</span>}
        </div>
      </form>
      <Card className="border-destructive/40">
        <CardHeader title="Delete project" description="Stops it everywhere and removes its deployments, variables and settings. This happens in the background." />
        <CardFooter className="mt-5">
          <ErrorText error={remove.error} />
          <Confirm
            className="ml-auto"
            variant="destructive"
            size="sm"
            disabled={remove.isPending || app.deleting}
            title={`Delete ${app.name}?`}
            text="The project goes offline and cannot be recovered."
            action="Delete project"
            onConfirm={() => remove.mutate()}
          >
            {app.deleting ? "Deleting…" : "Delete project"}
          </Confirm>
        </CardFooter>
      </Card>
    </div>
  )
}
