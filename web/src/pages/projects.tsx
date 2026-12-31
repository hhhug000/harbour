import { useQuery } from "@tanstack/react-query"
import { FileArchive, FolderGit2, GitBranch, Plus, Search } from "lucide-react"
import { useState } from "react"
import { Link } from "react-router"

import { Empty, ErrorText, PageTitle, Status } from "@/components/common"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { ago, api, type App, type User } from "@/lib/api"

export function sourceLabel(d: { trigger: string; commitSha: string | null; commitMessage: string | null }) {
  if (d.commitSha) return d.commitMessage || d.commitSha.slice(0, 7)
  return d.trigger === "upload" ? "ZIP upload" : "Earlier version"
}

const NewButton = () => (
  <Button asChild>
    <Link to="/new">
      <Plus aria-hidden /> New project
    </Link>
  </Button>
)

export function ProjectsPage({ me }: { me: User }) {
  const apps = useQuery({ queryKey: ["apps"], queryFn: () => api<App[]>("GET", "/apps"), refetchInterval: 5000 })
  const [search, setSearch] = useState("")
  const shown = apps.data?.filter((a) => `${a.name} ${a.hostname}`.toLowerCase().includes(search.toLowerCase()))
  return (
    <>
      <PageTitle action={<NewButton />}>Projects</PageTitle>
      <ErrorText error={apps.error} />
      {!!apps.data?.length && (
        <div className="relative">
          <Search className="absolute top-3 left-3 size-4 text-muted-foreground" aria-hidden />
          <Input className="h-10 pl-9" type="search" aria-label="Search projects" placeholder="Search projects…" value={search} onChange={(e) => setSearch(e.target.value)} />
        </div>
      )}
      {apps.data?.length === 0 && (
        <Empty title="No projects yet">
          <p>Deploy a repository or a ZIP file and it gets its own address.</p>
          <NewButton />
        </Empty>
      )}
      {!!apps.data?.length && shown?.length === 0 && <p className="text-sm text-muted-foreground">No project matches “{search}”.</p>}
      <ul className="grid gap-4 empty:hidden sm:grid-cols-2 xl:grid-cols-3">
        {shown?.map((a) => (
          <ProjectCard key={a.id} app={a} mine={a.ownerUserId === me.id} />
        ))}
      </ul>
    </>
  )
}

function ProjectCard({ app: a, mine }: { app: App; mine: boolean }) {
  const Source = a.sourceType === "zip" ? FileArchive : a.sourceType === "github" ? FolderGit2 : GitBranch
  return (
    <li className="group relative flex flex-col gap-4 rounded-xl border bg-card p-5 transition-[border-color,box-shadow] focus-within:ring-[3px] focus-within:ring-ring/50 hover:border-foreground/25 hover:shadow-sm">
      <div className="flex items-center gap-3">
        <span className="grid size-10 shrink-0 place-items-center rounded-full border bg-muted text-sm font-semibold uppercase" aria-hidden>
          {a.name.slice(0, 1)}
        </span>
        <div className="min-w-0">
          <Link to={`/projects/${a.id}`} className="block truncate font-medium outline-none after:absolute after:inset-0">
            {a.name}
          </Link>
          <a href={a.url} target="_blank" rel="noreferrer" className="relative z-10 block truncate text-sm text-muted-foreground hover:text-foreground hover:underline">
            {a.hostname}
          </a>
        </div>
      </div>
      <p className="flex min-w-0 items-center gap-2 text-sm">
        <Source className="size-4 shrink-0 text-muted-foreground" aria-hidden />
        <span className="truncate">{a.deleting ? "Being removed from its servers" : a.last ? sourceLabel(a.last) : "Not deployed yet"}</span>
      </p>
      <div className="flex items-center justify-between gap-3 text-sm text-muted-foreground">
        <Status value={a.deleting ? "deleting" : a.last?.status} />
        <span className="truncate">{mine ? a.last && ago(a.last.createdAt) : a.owner}</span>
      </div>
    </li>
  )
}
