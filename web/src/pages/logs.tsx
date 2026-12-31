import { ArrowDownToLine, Search } from "lucide-react"
import { useEffect, useMemo, useRef, useState } from "react"
import { useParams } from "react-router"

import { Dot, PageTitle } from "@/components/common"
import { Button } from "@/components/ui/button"
import { Input, Select } from "@/components/ui/input"
import { cn } from "@/lib/utils"

interface Line {
  key: number
  at: string
  stream: "stdout" | "stderr" | "note"
  server: string
  number: number
  copy: number
  line: string
}

const keep = 5000
const time = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" })

/** Follows a project's output. A reconnect starts again from the recent lines. */
function useLogs(id: string) {
  const [lines, setLines] = useState<Line[]>([])
  const [state, setState] = useState<"connecting" | "live" | "lost">("connecting")
  const [servers, setServers] = useState<number | null>(null)
  useEffect(() => {
    let key = 0
    const source = new EventSource(`/api/apps/${id}/logs`)
    const on = <T,>(event: string, handle: (data: T) => void) => source.addEventListener(event, (e) => handle(JSON.parse((e as MessageEvent<string>).data) as T))
    on<{ servers: number }>("start", (d) => {
      setLines([])
      setServers(d.servers)
      setState("live")
    })
    on<{ servers: number }>("servers", (d) => setServers(d.servers))
    on<{ lines: Omit<Line, "key">[]; skipped: number }>("lines", (d) =>
      setLines((old) => {
        const next = d.lines.map((l) => ({ ...l, key: key++ }))
        if (d.skipped > 0)
          next.unshift({ key: key++, at: next[0]?.at ?? new Date().toISOString(), stream: "note", server: "", number: 0, copy: 0, line: `${d.skipped} lines were skipped: the app writes faster than they can be shown` })
        // Servers report independently, so put neighbours in order.
        return [...old, ...next].sort((a, b) => Date.parse(a.at) - Date.parse(b.at) || a.key - b.key).slice(-keep)
      }),
    )
    source.addEventListener("error", () => setState("lost"))
    return () => source.close()
  }, [id])
  return { lines, state, servers }
}

export function LogsPage() {
  const { id = "" } = useParams()
  const { lines, state, servers } = useLogs(id)
  const [search, setSearch] = useState("")
  const [server, setServer] = useState("")
  const [stream, setStream] = useState("")
  const [follow, setFollow] = useState(true)
  const names = useMemo(() => [...new Set(lines.map((l) => l.server))].filter(Boolean).sort(), [lines])
  const copies = useMemo(() => lines.some((l) => l.copy > 1), [lines])
  const shown = useMemo(() => {
    const text = search.toLowerCase()
    return lines.filter((l) => l.stream === "note" || ((!server || l.server === server) && (!stream || l.stream === stream) && l.line.toLowerCase().includes(text)))
  }, [lines, search, server, stream])

  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (follow && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [shown, follow])

  return (
    <>
      <PageTitle
        action={state === "live" ? <Dot tone="good">Live</Dot> : <Dot tone="busy">{state === "lost" ? "Reconnecting" : "Connecting"}</Dot>}
        description="What your app prints, newest at the bottom. Logs of a replaced version are removed with it."
      >
        Logs
      </PageTitle>
      <div className="flex flex-wrap gap-2">
        <div className="relative min-w-48 flex-1">
          <Search className="absolute top-2.5 left-3 size-4 text-muted-foreground" aria-hidden />
          <Input className="pl-9" type="search" aria-label="Filter logs" placeholder="Filter logs…" value={search} onChange={(e) => setSearch(e.target.value)} />
        </div>
        <Select className="w-auto" aria-label="Output" value={stream} onChange={(e) => setStream(e.target.value)}>
          <option value="">All output</option>
          <option value="stderr">Errors (stderr)</option>
          <option value="stdout">Standard output</option>
        </Select>
        {names.length > 1 && (
          <Select className="w-auto" aria-label="Server" value={server} onChange={(e) => setServer(e.target.value)}>
            <option value="">All servers</option>
            {names.map((n) => (
              <option key={n}>{n}</option>
            ))}
          </Select>
        )}
      </div>
      <div className="relative">
        <div
          ref={box}
          tabIndex={0}
          role="log"
          aria-label="Project log"
          className="h-[max(24rem,calc(100svh-19rem))] overflow-auto rounded-xl border bg-card py-3 font-mono text-xs leading-5"
          onScroll={(e) => {
            const el = e.currentTarget
            setFollow(el.scrollHeight - el.scrollTop - el.clientHeight < 40)
          }}
        >
          {shown.map((l) => (
            <div
              key={l.key}
              className={cn(
                "flex gap-4 px-4 hover:bg-muted",
                l.stream === "stderr" && "bg-destructive/5 text-destructive hover:bg-destructive/10",
                l.stream === "note" && "text-muted-foreground italic",
              )}
            >
              <time dateTime={l.at} title={new Date(l.at).toLocaleString()} className="shrink-0 text-muted-foreground tabular-nums">
                {time.format(new Date(l.at))}
              </time>
              {l.stream !== "note" && (
                <span className={cn("hidden shrink-0 truncate text-muted-foreground sm:block", copies ? "w-44" : "w-28")}>
                  {names.length > 1 && `${l.server} `}#{l.number}
                  {copies && ` copy ${l.copy}`}
                </span>
              )}
              <span className="min-w-0 break-words whitespace-pre-wrap">{l.line || " "}</span>
            </div>
          ))}
          {shown.length === 0 && state === "live" && (
            <p className="px-4 font-sans text-sm text-muted-foreground">
              {lines.length ? "No line matches the filter." : servers === 0 ? "This project is not running yet. Its output appears here once it is deployed." : "Waiting for output…"}
            </p>
          )}
        </div>
        {!follow && (
          <Button size="sm" className="absolute right-5 bottom-4 shadow-md" onClick={() => setFollow(true)}>
            <ArrowDownToLine aria-hidden /> Follow
          </Button>
        )}
      </div>
    </>
  )
}
