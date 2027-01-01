import { Search } from "lucide-react"
import { useMemo, useState } from "react"
import { useParams } from "react-router"

import { Dot, PageTitle } from "@/components/common"
import { LogLines, noLines, Terminal, useLogs } from "@/components/log-view"
import { Input, Select } from "@/components/ui/input"

export function LogsPage() {
  const { id = "" } = useParams()
  const { lines, state, servers } = useLogs(id)
  const [search, setSearch] = useState("")
  const [server, setServer] = useState("")
  const [stream, setStream] = useState("")
  const names = useMemo(() => [...new Set(lines.map((l) => l.server))].filter(Boolean).sort(), [lines])
  const shown = useMemo(() => {
    const text = search.toLowerCase()
    return lines.filter((l) => l.stream === "note" || ((!server || l.server === server) && (!stream || l.stream === stream) && l.line.toLowerCase().includes(text)))
  }, [lines, search, server, stream])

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
      <div className="flex overflow-hidden rounded-xl border">
        <Terminal label="Project log" className="h-[max(24rem,calc(100svh-19rem))]" content={shown}>
          <LogLines lines={shown} />
          {shown.length === 0 && state === "live" && <p className="px-4 font-sans text-sm text-terminal-muted">{lines.length ? "No line matches the filter." : noLines(servers)}</p>}
        </Terminal>
      </div>
    </>
  )
}
