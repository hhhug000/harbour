import { useQuery } from "@tanstack/react-query"
import { FileArchive, FolderGit2, GitBranch } from "lucide-react"
import { useState } from "react"
import { useNavigate } from "react-router"

import { ErrorText, Field, PageTitle, useAction } from "@/components/common"
import { defaults, ProjectForm } from "@/components/project-form"
import { Button } from "@/components/ui/button"
import { Select } from "@/components/ui/input"
import { api, type Org, type SourceType } from "@/lib/api"
import { cn } from "@/lib/utils"

const sources = [
  ["github", "GitHub", "From your linked account", FolderGit2],
  ["git", "Git URL", "Any repository over HTTPS", GitBranch],
  ["zip", "ZIP file", "Upload it after this step", FileArchive],
] as const

export function NewProject() {
  const navigate = useNavigate()
  const [value, setValue] = useState(defaults)
  const [source, setSource] = useState<SourceType>("git")
  const [token, setToken] = useState<string | null>(null)
  const [org, setOrg] = useState("")
  const orgs = useQuery({ queryKey: ["orgs"], queryFn: () => api<Org[]>("GET", "/orgs") })
  const create = useAction(
    () => api<{ id: string }>("POST", "/apps", { ...value, sourceType: source, gitToken: token ?? "", orgId: org || null }),
    ({ id }) => navigate(`/projects/${id}`),
  )
  return (
    <form
      className="flex max-w-4xl flex-col gap-6"
      onSubmit={(e) => {
        e.preventDefault()
        create.mutate()
      }}
    >
      <PageTitle>New project</PageTitle>
      <ProjectForm
        value={value}
        onChange={setValue}
        source={source}
        token={token}
        onToken={setToken}
        sourcePicker={
          <>
            <fieldset className="grid gap-3 sm:grid-cols-3">
              <legend className="sr-only">Deploy from</legend>
              {sources.map(([key, label, hint, Icon]) => (
                <label
                  key={key}
                  className={cn(
                    "flex cursor-pointer items-center gap-3 rounded-lg border p-4 text-sm transition-colors hover:border-foreground/30 has-focus-visible:ring-[3px] has-focus-visible:ring-ring/50",
                    source === key && "border-foreground hover:border-foreground",
                  )}
                >
                  <input type="radio" name="source" className="sr-only" checked={source === key} onChange={() => setSource(key)} />
                  <Icon className="size-5 shrink-0" aria-hidden />
                  <span>
                    <span className="block font-medium">{label}</span>
                    <span className="block text-[13px] text-muted-foreground">{hint}</span>
                  </span>
                </label>
              ))}
            </fieldset>
            {!!orgs.data?.length && (
              <Field label="Owner">
                {(id) => (
                  <Select id={id} value={org} onChange={(e) => setOrg(e.target.value)}>
                    <option value="">Me</option>
                    {orgs.data.map((o) => (
                      <option key={o.id} value={o.id}>
                        {o.name}
                      </option>
                    ))}
                  </Select>
                )}
              </Field>
            )}
          </>
        }
      />
      <ErrorText error={create.error} />
      <Button className="self-start" disabled={create.isPending}>
        Create project
      </Button>
    </form>
  )
}
