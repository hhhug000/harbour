import { useQuery } from "@tanstack/react-query"
import { ExternalLink, Plus } from "lucide-react"
import { Link } from "react-router"

import { ErrorText, PageTitle, Status } from "@/components/common"
import { Button } from "@/components/ui/button"
import { Card, CardDescription } from "@/components/ui/card"
import { api, type App } from "@/lib/api"

export function AppsPage() {
  const apps = useQuery({ queryKey: ["apps"], queryFn: () => api<App[]>("GET", "/apps"), refetchInterval: 5000 })
  return (
    <>
      <PageTitle
        action={
          <Button asChild>
            <Link to="/new">
              <Plus aria-hidden /> New app
            </Link>
          </Button>
        }
      >
        Apps
      </PageTitle>
      <ErrorText error={apps.error} />
      {apps.data?.length === 0 && (
        <Card>
          <CardDescription>No apps yet. Create one from a repository or a ZIP file.</CardDescription>
        </Card>
      )}
      <ul className="flex flex-col divide-y rounded-xl border empty:hidden">
        {apps.data?.map((a) => (
          <li key={a.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-3">
            <Link to={`/apps/${a.id}`} className="font-medium hover:underline">
              {a.name}
            </Link>
            <a href={a.url} target="_blank" rel="noreferrer" className="flex items-center gap-1 text-sm text-muted-foreground hover:underline">
              {a.hostname} <ExternalLink className="size-3" aria-hidden />
            </a>
            <span className="ml-auto flex items-center gap-3 text-sm text-muted-foreground">
              {a.live.length > 0 && `Live on ${a.live.length} ${a.live.length === 1 ? "server" : "servers"}`}
              <Status value={a.lastStatus} />
            </span>
          </li>
        ))}
      </ul>
    </>
  )
}
