import { useEffect, useRef, useState } from "react"
import { Link, useNavigate, useParams } from "react-router"

import { ErrorText, list, PageTitle, Status, useAction } from "@/components/common"
import { Button } from "@/components/ui/button"
import { Card, CardHeader } from "@/components/ui/card"
import { api, type Deployment, type Step, when } from "@/lib/api"
import { cn } from "@/lib/utils"
import { sourceLabel } from "@/pages/projects"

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
  const { id: appId = "", deployment: id = "" } = useParams()
  const navigate = useNavigate()
  const { state, lines, lost } = useEvents(id, () => navigate("/"))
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
        description={
          <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <Status value={d.status} />
            <span>{d.kind === "teardown" ? "Deleting the project" : d.kind === "redeploy" ? "Running an earlier version again" : sourceLabel(d)}</span>
            {d.framework && <span>{d.framework}</span>}
            <span>
              {when(d.createdAt)}
              {d.triggeredBy ? ` by ${d.triggeredBy}` : d.trigger === "webhook" ? " by a push" : ""}
            </span>
            {lost && <span>Reconnecting…</span>}
          </span>
        }
        action={
          <>
            {!d.finishedAt && d.kind !== "teardown" && (
              <Button variant="outline" disabled={cancel.isPending || cancel.isSuccess} onClick={() => cancel.mutate()}>
                {cancel.isSuccess ? "Cancelling…" : "Cancel"}
              </Button>
            )}
            {d.status === "succeeded" && (
              <Button variant="outline" asChild>
                <Link to={`/projects/${appId}/logs`}>View app logs</Link>
              </Button>
            )}
          </>
        }
      >
        Deployment #{d.number}
      </PageTitle>
      <ErrorText error={cancel.error ?? (state.steps.some((s) => s.error === d.error) ? null : d.error)} />

      <div className="grid items-start gap-6 xl:grid-cols-[20rem_1fr]">
        <Card>
          <CardHeader title="Steps" />
          <ol className={cn(list, "mt-4 [&>li]:py-2.5")}>
            {state.steps.map((s) => (
              <li key={s.id} className={cn(s.state === "skipped" && "opacity-60")}>
                <span className="min-w-0 flex-1">
                  <span className="block font-medium">{stepNames[s.kind] ?? s.kind}</span>
                  {s.node && <span className="block text-[13px] text-muted-foreground">{s.node}</span>}
                </span>
                <Status value={s.state === "succeeded" ? "done" : s.state} />
                {s.error && <p className="w-full break-words text-destructive">{s.error}</p>}
              </li>
            ))}
          </ol>
        </Card>
        <Card>
          <CardHeader title="Build and rollout log" />
          <div
            ref={box}
            tabIndex={0}
            role="log"
            aria-label="Deployment log"
            className="mt-4 h-[32rem] overflow-auto border-t bg-muted/40 px-6 py-3 font-mono text-xs leading-5"
            onScroll={(e) => {
              const el = e.currentTarget
              pinned.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40
            }}
          >
            {lines.map((l) => (
              <div
                key={l.id}
                className={cn("break-words whitespace-pre-wrap", l.stream === "stderr" && "text-destructive", l.stream === "system" && "font-semibold")}
              >
                {l.line}
              </div>
            ))}
          </div>
        </Card>
      </div>
    </>
  )
}
