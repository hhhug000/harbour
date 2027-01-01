import { useQuery } from "@tanstack/react-query"
import { FileArchive, FolderGit2, GitBranch, Plus, Search } from "lucide-react"
import { useState } from "react"
import { Link } from "react-router"

import { Preview, Scene } from "@/components/art"
import { Empty, ErrorText, PageTitle, Status } from "@/components/common"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { ago, api, type App, type User } from "@/lib/api"

export function sourceLabel(d: { trigger: string; commitSha: string | null; commitMessage: string | null }) {
  if (d.commitSha) return d.commitMessage || d.commitSha.slice(0, 7)
  return d.trigger === "upload" ? "Uploaded files" : "Earlier version"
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
        <Empty title="No projects yet" art={<Scene wide className="h-52 w-full max-w-md rounded-lg" />}>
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
    <li className="group relative flex flex-col overflow-hidden rounded-xl border bg-card transition-[border-color,box-shadow] focus-within:ring-[3px] focus-within:ring-ring/50 hover:border-primary/50 hover:shadow-md">
      <div className="overflow-hidden border-b">
        <Preview app={a} className="transition-transform duration-300 group-hover:scale-[1.02] motion-reduce:transition-none" />
      </div>
      <div className="flex flex-1 flex-col gap-3 p-5">
        <div className="min-w-0">
          <div className="flex items-center justify-between gap-3">
            <Link to={`/projects/${a.id}`} className="truncate font-semibold tracking-tight outline-none after:absolute after:inset-0">
              {a.name}
            </Link>
            <Status value={a.deleting ? "deleting" : a.last?.status} />
          </div>
          <a href={a.url} target="_blank" rel="noreferrer" className="relative z-10 inline-block max-w-full truncate align-top text-sm text-link hover:underline">
            {a.hostname}
          </a>
        </div>
        <div className="mt-auto flex items-center justify-between gap-3 text-[13px] text-muted-foreground">
          <span className="flex min-w-0 items-center gap-2">
            <Source className="size-4 shrink-0" aria-hidden />
            <span className="truncate">{a.deleting ? "Being removed from its servers" : a.last ? sourceLabel(a.last) : "Not deployed yet"}</span>
          </span>
          <span className="max-w-[45%] shrink-0 truncate">{mine ? a.last && ago(a.last.createdAt) : a.owner}</span>
        </div>
      </div>
    </li>
  )
}
