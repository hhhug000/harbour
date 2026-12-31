import { useQuery } from "@tanstack/react-query"
import { useEffect, useState } from "react"
import { useNavigate } from "react-router"

import { ErrorText, Field, PageTitle, useAction } from "@/components/common"
import { defaults, SettingsForm } from "@/components/settings-form"
import { Button } from "@/components/ui/button"
import { Select } from "@/components/ui/input"
import { api, type Node, type Org, type SourceType } from "@/lib/api"

export function NewApp() {
  const navigate = useNavigate()
  const [value, setValue] = useState(defaults)
  const [source, setSource] = useState<SourceType>("git")
  const [token, setToken] = useState<string | null>(null)
  const [org, setOrg] = useState("")
  const orgs = useQuery({ queryKey: ["orgs"], queryFn: () => api<Org[]>("GET", "/orgs") })
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: () => api<Node[]>("GET", "/nodes") })
  const create = useAction(
    () => api<{ id: string }>("POST", "/apps", { ...value, sourceType: source, gitToken: token ?? "", orgId: org || null }),
    ({ id }) => navigate(`/apps/${id}`),
  )

  // Start with every server, in name order.
  useEffect(() => {
    if (nodes.data) setValue((v) => (v.nodeIds.length ? v : { ...v, nodeIds: nodes.data.map((n) => n.id) }))
  }, [nodes.data])

  return (
    <form
      className="flex flex-col gap-6"
      onSubmit={(e) => {
        e.preventDefault()
        create.mutate()
      }}
    >
      <PageTitle>New app</PageTitle>
      <SettingsForm
        value={value}
        onChange={setValue}
        source={source}
        token={token}
        onToken={setToken}
        sourcePicker={
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Deploy from">
              {(id) => (
                <Select id={id} value={source} onChange={(e) => setSource(e.target.value as SourceType)}>
                  <option value="git">Git repository URL</option>
                  <option value="github">GitHub (linked account)</option>
                  <option value="zip">ZIP file</option>
                </Select>
              )}
            </Field>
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
          </div>
        }
      />
      <ErrorText error={create.error} />
      <Button className="self-start" disabled={create.isPending}>
        Create app
      </Button>
    </form>
  )
}
