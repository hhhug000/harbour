import { useQuery } from "@tanstack/react-query"

import { Dot, ErrorText, list, Status } from "@/components/common"
import { Card, CardFooter, CardHeader } from "@/components/ui/card"
import { ago, api, type Scale, when } from "@/lib/api"
import { cn } from "@/lib/utils"

const cores = (millis: number) => (millis / 1000).toLocaleString(undefined, { maximumFractionDigits: 2 })

function Meter({ label, used, limit, text }: { label: string; used: number | null; limit: number; text: string }) {
  const percent = used === null ? 0 : Math.min(100, (used / limit) * 100)
  return (
    <div className="min-w-40 flex-1 space-y-1.5">
      <p className="flex justify-between gap-3 text-[13px]">
        <span className="text-muted-foreground">{label}</span>
        <span className="tabular-nums">{text}</span>
      </p>
      <div className="h-1.5 overflow-hidden rounded-full bg-accent" role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(percent)}>
        <div className={cn("h-full rounded-full transition-[width]", percent > 90 ? "bg-destructive" : percent > 70 ? "bg-busy" : "bg-foreground")} style={{ width: `${percent}%` }} />
      </div>
    </div>
  )
}

/** The running copies of a project, what they use, and what scaling did. */
export function Scaling({ app }: { app: string }) {
  const scale = useQuery({ queryKey: ["scale", app], queryFn: () => api<Scale>("GET", `/apps/${app}/scale`), refetchInterval: 5000 })
  const s = scale.data
  if (!s) return <ErrorText error={scale.error} />
  const latest = s.events[0]
  const range = s.minCopies === s.maxCopies ? `${s.maxCopies} ${s.maxCopies === 1 ? "copy" : "copies"}` : `${s.minCopies} to ${s.maxCopies} copies`
  return (
    <Card>
      <CardHeader
        title="Copies"
        description={
          s.enabled
            ? `Harbour runs ${range}, each with up to ${s.maxMemoryMb} MB and ${cores(s.maxCpuMillis)} CPU cores, depending on how busy the project is.`
            : `Harbour runs ${range}. Automatic scaling is off.`
        }
      />
      {s.copies.length === 0 && <p className="px-6 pt-2 pb-5 text-sm text-muted-foreground">Not running.</p>}
      <ul className={`mt-5 ${list}`}>
        {s.copies.map((c) => (
          <li key={c.copy} className="gap-x-8">
            <span className="w-36">
              <span className="block truncate font-medium">{c.server}</span>
              <span className="block text-[13px] text-muted-foreground">{c.offline ? <Dot tone="bad">Server offline</Dot> : `Copy ${c.copy}, version #${c.number}`}</span>
            </span>
            <Meter label="CPU" used={c.usedCpuMillis} limit={c.cpuMillis} text={`${c.usedCpuMillis === null ? "–" : cores(c.usedCpuMillis)} of ${cores(c.cpuMillis)}`} />
            <Meter label="Memory" used={c.usedMemoryMb} limit={c.memoryMb} text={`${c.usedMemoryMb === null ? "–" : Math.round(c.usedMemoryMb)} of ${c.memoryMb} MB`} />
          </li>
        ))}
      </ul>
      {latest && (
        <CardFooter className="block">
          <details>
            <summary className="cursor-pointer">
              Last change {ago(latest.createdAt)}: <span className="text-foreground">{latest.reason}</span>
            </summary>
            <ul className="mt-3 space-y-2">
              {s.events.map((e) => (
                <li key={e.id} className="flex flex-wrap gap-x-4 gap-y-1">
                  <span className="w-24 shrink-0" title={when(e.createdAt)}>
                    {ago(e.createdAt)}
                  </span>
                  <span className="min-w-0 flex-1 text-foreground">{e.reason}</span>
                  <Status value={e.status === "succeeded" ? "done" : e.status} />
                  {e.error && <span className="w-full break-words text-destructive">{e.error}</span>}
                </li>
              ))}
            </ul>
          </details>
        </CardFooter>
      )}
    </Card>
  )
}
