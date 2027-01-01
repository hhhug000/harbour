import { ArrowDownToLine } from "lucide-react"
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react"

import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"

export interface Line {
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
export function useLogs(id: string, tail = 500) {
  const [lines, setLines] = useState<Line[]>([])
  const [state, setState] = useState<"connecting" | "live" | "lost">("connecting")
  const [servers, setServers] = useState<number | null>(null)
  useEffect(() => {
    let key = 0
    const source = new EventSource(`/api/apps/${id}/logs?tail=${tail}`)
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
  }, [id, tail])
  return { lines, state, servers }
}

/** A dark panel that stays at the newest line until somebody scrolls up. */
export function Terminal({ label, className, content, children }: { label: string; className?: string; content: unknown; children: ReactNode }) {
  const [follow, setFollow] = useState(true)
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (follow && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [content, follow])
  return (
    <div className="relative min-h-0 flex-1">
      <div
        ref={box}
        tabIndex={0}
        role="log"
        aria-label={label}
        className={cn(
          "overflow-auto bg-terminal py-3 font-mono text-xs leading-5 text-terminal-foreground [color-scheme:dark] outline-none selection:bg-primary focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset",
          className,
        )}
        onScroll={(e) => {
          const el = e.currentTarget
          setFollow(el.scrollHeight - el.scrollTop - el.clientHeight < 40)
        }}
      >
        {children}
      </div>
      {!follow && (
        <Button size="sm" className="absolute right-5 bottom-4 shadow-md" onClick={() => setFollow(true)}>
          <ArrowDownToLine aria-hidden /> Follow
        </Button>
      )}
    </div>
  )
}

export function LogLines({ lines, compact }: { lines: Line[]; compact?: boolean }) {
  const servers = useMemo(() => new Set(lines.map((l) => l.server).filter(Boolean)).size, [lines])
  const copies = useMemo(() => lines.some((l) => l.copy > 1), [lines])
  return lines.map((l) => (
    <div
      key={l.key}
      className={cn("flex gap-4 px-4 hover:bg-white/5", l.stream === "stderr" && "bg-red-400/10 text-red-300 hover:bg-red-400/15", l.stream === "note" && "text-terminal-muted italic")}
    >
      <time dateTime={l.at} title={new Date(l.at).toLocaleString()} className="shrink-0 text-terminal-muted tabular-nums">
        {time.format(new Date(l.at))}
      </time>
      {l.stream !== "note" && !compact && (
        <span className={cn("hidden shrink-0 truncate text-terminal-muted sm:block", copies ? "w-44" : "w-28")}>
          {servers > 1 && `${l.server} `}#{l.number}
          {copies && ` copy ${l.copy}`}
        </span>
      )}
      <span className="min-w-0 break-words whitespace-pre-wrap">{l.line || " "}</span>
    </div>
  ))
}

export function noLines(servers: number | null) {
  return servers === 0 ? "This project is not running yet. Its output appears here once it is deployed." : "Waiting for output…"
}
