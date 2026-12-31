import { useQuery } from "@tanstack/react-query"
import { useEffect, useRef, useState } from "react"
import { Link, useNavigate, useParams } from "react-router"

import { ErrorText, PageTitle, Status, useAction } from "@/components/common"
import { Button } from "@/components/ui/button"
import { Card, CardTitle } from "@/components/ui/card"
import { api, type App, type Deployment, type Step, when } from "@/lib/api"
import { cn } from "@/lib/utils"

interface Line {
  id: number
  stream: string
  line: string
}
interface State {
  deployment: Deployment
  steps: Step[]
}

/** Follows a deployment. EventSource reconnects and resumes by itself. */
function useEvents(id: string, onDeleted: () => void) {
  const [state, setState] = useState<State | null>(null)
  const [lines, setLines] = useState<Line[]>([])
  const [lost, setLost] = useState(false)
  const deleted = useRef(onDeleted)
  deleted.current = onDeleted

  useEffect(() => {
    setState(null)
    setLines([])
    const source = new EventSource(`/api/deployments/${id}/events`)
    let batch: Line[] = []
    const flush = setInterval(() => {
      if (batch.length === 0) return
      const next = batch
      batch = []
      setLines((old) => [...old, ...next].slice(-5000))
    }, 100)
    source.addEventListener("open", () => setLost(false))
    source.addEventListener("error", () => setLost(true))
    source.addEventListener("log", (e) => batch.push(JSON.parse(e.data) as Line))
    source.addEventListener("state", (e) => setState(JSON.parse(e.data) as State))
    source.addEventListener("done", (e) => {
      source.close()
      setLost(false)
      if ((JSON.parse(e.data) as { deleted: boolean }).deleted) deleted.current()
    })
    return () => {
      source.close()
      clearInterval(flush)
    }
  }, [id])
  return { state, lines, lost }
}

const stepNames: Record<string, string> = {
  fetch: "Fetch source",
  build: "Build and push image",
  start: "Start and check",
  promote: "Switch traffic",
  soak: "Watch canary",
  retire: "Remove old containers",
  restore: "Restore previous version",
}

export function DeploymentPage() {
  const { id = "" } = useParams()
  const navigate = useNavigate()
  const { state, lines, lost } = useEvents(id, () => navigate("/"))
  const appId = state?.deployment.appId
  const app = useQuery({ queryKey: ["app", appId], queryFn: () => api<App>("GET", `/apps/${appId}`), enabled: !!appId })
  const cancel = useAction(() => api("POST", `/deployments/${id}/cancel`))

  const box = useRef<HTMLDivElement>(null)
  const pinned = useRef(true)
  useEffect(() => {
    if (pinned.current && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [lines])

  if (!state) return lost ? <ErrorText error="This deployment cannot be loaded." /> : null
  const d = state.deployment
  return (
    <>
      <PageTitle
        action={
          !d.finishedAt &&
          d.kind !== "teardown" && (
            <Button variant="outline" disabled={cancel.isPending || cancel.isSuccess} onClick={() => cancel.mutate()}>
              {cancel.isSuccess ? "Cancelling…" : "Cancel"}
            </Button>
          )
        }
      >
        <Link to={`/apps/${d.appId}`} className="hover:underline">
          {app.data?.name ?? "App"}
        </Link>{" "}
        #{d.number}
      </PageTitle>
      <div className="-mt-3 flex flex-wrap items-center gap-3 text-sm text-muted-foreground">
        <Status value={d.status} />
        {d.kind === "teardown" ? "Deleting the app" : d.kind === "redeploy" ? "Running an earlier version again" : d.commitSha?.slice(0, 7)}
        <span>
          {when(d.createdAt)}
          {d.triggeredBy ? ` by ${d.triggeredBy}` : d.trigger === "webhook" ? " by a push" : ""}
        </span>
        {lost && <span>Reconnecting…</span>}
      </div>
      <ErrorText error={cancel.error ?? (state.steps.some((s) => s.error === d.error) ? null : d.error)} />

      <Card>
        <CardTitle>Steps</CardTitle>
        <ol className="flex flex-col divide-y">
          {state.steps.map((s) => (
            <li key={s.id} className={cn("flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-sm", s.state === "skipped" && "opacity-60")}>
              <span className="font-medium">{stepNames[s.kind] ?? s.kind}</span>
              {s.node && <span className="text-muted-foreground">{s.node}</span>}
              <span className="ml-auto">
                <Status value={s.state} />
              </span>
              {s.error && <p className="w-full text-destructive">{s.error}</p>}
            </li>
          ))}
        </ol>
      </Card>

      <Card>
        <CardTitle>Log</CardTitle>
        <div
          ref={box}
          tabIndex={0}
          aria-label="Deployment log"
          className="h-96 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-5"
          onScroll={(e) => {
            const el = e.currentTarget
            pinned.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40
          }}
        >
          {lines.map((l) => (
            <div
              key={l.id}
              className={cn("break-all whitespace-pre-wrap", l.stream === "stderr" && "text-destructive", l.stream === "system" && "font-semibold")}
            >
              {l.line}
            </div>
          ))}
        </div>
      </Card>
    </>
  )
}
