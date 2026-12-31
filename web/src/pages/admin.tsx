import { useQuery } from "@tanstack/react-query"
import { ArrowDown, ArrowUp, X } from "lucide-react"
import { type FormEvent, type ReactNode, useState } from "react"

import { Dot, ErrorText, Field, list, PageTitle, useAction } from "@/components/common"
import { NumberField, useSettings } from "@/components/section-form"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardBody, CardFooter, CardHeader } from "@/components/ui/card"
import { Confirm } from "@/components/ui/confirm"
import { Input, Select } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { ago, api, type App, type Node, type Org, type Overrides, type User } from "@/lib/api"

interface Account extends User {
  disabled: boolean
  lastLogin: string | null
}
interface Grant {
  id: string
  pattern: string
  holder: string
  orgId: string | null
}

const useNodes = () => useQuery({ queryKey: ["nodes"], queryFn: () => api<Node[]>("GET", "/nodes"), refetchInterval: 5000 })
const useUsers = () => useQuery({ queryKey: ["users"], queryFn: () => api<Account[]>("GET", "/users") })
const useOrgs = () => useQuery({ queryKey: ["orgs"], queryFn: () => api<Org[]>("GET", "/orgs") })

/** The "add one more" row at the bottom of a card. */
function AddRow({ onSubmit, button, busy, error, children }: { onSubmit: () => void; button: string; busy?: boolean; error?: unknown; children: ReactNode }) {
  return (
    <CardFooter>
      <form
        className="flex w-full flex-wrap items-center gap-2 text-foreground"
        onSubmit={(e: FormEvent) => {
          e.preventDefault()
          onSubmit()
        }}
      >
        {children}
        <Button variant="outline" disabled={busy}>
          {button}
        </Button>
      </form>
      <ErrorText error={error} />
    </CardFooter>
  )
}

const move = (ids: string[], from: number, to: number) => {
  const next = [...ids]
  next.splice(to, 0, ...next.splice(from, 1))
  return next
}

function MoveButtons({ index, count, onMove }: { index: number; count: number; onMove: (to: number) => void }) {
  return (
    <span className="flex">
      <Button type="button" variant="ghost" size="icon" aria-label="Move up" disabled={index === 0} onClick={() => onMove(index - 1)}>
        <ArrowUp aria-hidden />
      </Button>
      <Button type="button" variant="ghost" size="icon" aria-label="Move down" disabled={index === count - 1} onClick={() => onMove(index + 1)}>
        <ArrowDown aria-hidden />
      </Button>
    </span>
  )
}

export function Servers() {
  const nodes = useNodes()
  const [name, setName] = useState("")
  const [token, setToken] = useState<{ name: string; value: string } | null>(null)
  const add = useAction(
    () => api<{ token: string }>("POST", "/nodes", { name, isBuilder: nodes.data?.length === 0 }),
    (r) => {
      setToken({ name, value: r.token })
      setName("")
    },
  )
  const rotate = useAction(async (n: Node) => {
    const r = await api<{ token: string }>("POST", `/nodes/${n.id}/token`)
    setToken({ name: n.name, value: r.token })
  })
  const update = useAction((n: Node) => api("PATCH", `/nodes/${n.id}`, { name: n.name, isBuilder: n.isBuilder, acceptsApps: n.acceptsApps }))
  const order = useAction((ids: string[]) => api("PUT", "/nodes", { order: ids }))
  const remove = useAction((n: Node) => api("DELETE", `/nodes/${n.id}`))
  const ids = nodes.data?.map((n) => n.id) ?? []
  return (
    <>
      <PageTitle description="A project starts on the emptiest server that is online and takes projects. Between equals, the order here decides.">Servers</PageTitle>
      {token && (
        <Card className="border-foreground/40">
          <CardHeader
            title={`Token for ${token.name}`}
            description="Set it as HARBOUR_NODE_TOKEN in that server's agent stack. It is not shown again."
            action={
              <Button variant="ghost" size="icon" aria-label="Hide token" onClick={() => setToken(null)}>
                <X aria-hidden />
              </Button>
            }
          />
          <CardBody>
            <code className="rounded-md bg-muted p-3 text-[13px] break-all select-all">{token.value}</code>
          </CardBody>
        </Card>
      )}
      <ErrorText error={nodes.error ?? rotate.error ?? update.error ?? order.error ?? remove.error} />
      {nodes.data?.map((n, i) => (
        <Card key={n.id}>
          <CardHeader
            title={n.name}
            description={
              <span className="flex flex-wrap gap-x-4 gap-y-1">
                <Dot tone={n.online ? "good" : "bad"}>{n.online ? "Online" : n.lastSeenAt ? `Offline, last seen ${ago(n.lastSeenAt)}` : "Never connected"}</Dot>
                <span>{n.advertiseAddr}</span>
                <span>
                  {n.apps} {n.apps === 1 ? "project" : "projects"}
                </span>
              </span>
            }
            action={<MoveButtons index={i} count={ids.length} onMove={(to) => order.mutate(move(ids, i, to))} />}
          />
          <CardBody className="grid sm:grid-cols-2">
            <Switch
              label="Runs projects"
              hint="When off, projects leave this server with their next deployment."
              checked={n.acceptsApps}
              disabled={update.isPending}
              onCheckedChange={(acceptsApps) => update.mutate({ ...n, acceptsApps })}
            />
            <Switch label="Builds images" hint="Builds go to the least busy of these servers." checked={n.isBuilder} disabled={update.isPending} onCheckedChange={(isBuilder) => update.mutate({ ...n, isBuilder })} />
          </CardBody>
          <CardFooter className="justify-end">
            <Confirm
              variant="outline"
              size="sm"
              title={`Replace the token of ${n.name}?`}
              text="Its agent stops working until you give it the new token. Projects on it keep running."
              action="Replace token"
              onConfirm={() => rotate.mutate(n)}
            >
              New token
            </Confirm>
            <Confirm variant="outline" size="sm" title={`Remove ${n.name}?`} text="Harbour forgets this server. That only works once no project runs on it." action="Remove server" onConfirm={() => remove.mutate(n)}>
              Remove
            </Confirm>
          </CardFooter>
        </Card>
      ))}
      <Card>
        <CardHeader title="Add a server" description="You get a token for the agent stack on that server." />
        <div className="h-5" />
        <AddRow button="Add server" busy={add.isPending} error={add.error} onSubmit={() => add.mutate()}>
          <Input className="max-w-64" required aria-label="Server name" placeholder="server-1" value={name} onChange={(e) => setName(e.target.value)} />
        </AddRow>
      </Card>
    </>
  )
}

export function ProjectOverrides() {
  const apps = useQuery({ queryKey: ["apps"], queryFn: () => api<App[]>("GET", "/apps") })
  const [open, setOpen] = useState<string | null>(null)
  const summary = (o: Overrides) => {
    const n = [o.memoryMb, o.cpuMillis, o.healthTimeout, o.strategy, o.soakSeconds, o.failurePolicy, o.minCopies, o.maxCopies].filter((x) => x !== null).length + (o.nodeIds.length ? 1 : 0)
    return n === 0 ? "Follows the settings" : `${n} ${n === 1 ? "override" : "overrides"}`
  }
  return (
    <>
      <PageTitle description="Exceptions for single projects: which servers they use, their limits and how they roll out.">Project overrides</PageTitle>
      <ErrorText error={apps.error} />
      <Card>
        {apps.data?.length === 0 && <p className="px-6 py-5 text-sm text-muted-foreground">There are no projects yet.</p>}
        <ul className={`${list} border-t-0`}>
          {apps.data?.map((a) => (
            <li key={a.id}>
              <span className="min-w-40 flex-1">
                <span className="block font-medium">{a.name}</span>
                <span className="block text-muted-foreground">
                  {a.hostname} · {a.owner}
                </span>
              </span>
              <span className="text-muted-foreground">
                {a.multiServer ? "Multiple servers" : "One server"}
                {a.overrides && ` · ${summary(a.overrides)}`}
              </span>
              <Button variant="outline" size="sm" aria-expanded={open === a.id} onClick={() => setOpen(open === a.id ? null : a.id)}>
                {open === a.id ? "Close" : "Edit"}
              </Button>
              {open === a.id && a.overrides && <OverrideForm app={a} initial={a.overrides} onSaved={() => setOpen(null)} />}
            </li>
          ))}
        </ul>
      </Card>
    </>
  )
}

function OverrideForm({ app, initial, onSaved }: { app: App; initial: Overrides; onSaved: () => void }) {
  const [v, setV] = useState(initial)
  const nodes = useNodes()
  const settings = useSettings().data
  const save = useAction(() => api("PUT", `/apps/${app.id}/overrides`, v), onSaved)
  const set = (change: Partial<Overrides>) => setV({ ...v, ...change })
  const number = (n: number) => (Number.isNaN(n) ? null : n)
  const strategies = { sequential: "One copy after another", canary: "Canary" } as const
  const policies = { rollback: "Roll every copy back", abort: "Stop where it is" } as const
  const standard = (text?: string) => `Standard${text ? ` (${text.toLowerCase()})` : ""}`
  return (
    <form
      className="flex w-full flex-col gap-5 border-t pt-5 pb-3"
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate()
      }}
    >
      <div className="space-y-2">
        <p className="font-medium">Servers</p>
        <p className="text-muted-foreground">
          {v.nodeIds.length
            ? app.multiServer
              ? "Its copies only go to these servers."
              : "Runs as one copy on one of these servers: its owner turned off multiple servers."
            : "Harbour chooses. Add servers to pin the project to them."}
        </p>
        <ol className="flex flex-col gap-2 empty:hidden">
          {v.nodeIds.map((id, i) => (
            <li key={id} className="flex items-center gap-2 rounded-md border py-1 pr-1 pl-3">
              <span className="flex-1">{nodes.data?.find((n) => n.id === id)?.name ?? "Unknown server"}</span>
              <MoveButtons index={i} count={v.nodeIds.length} onMove={(to) => set({ nodeIds: move(v.nodeIds, i, to) })} />
              <Button type="button" variant="ghost" size="icon" aria-label="Remove" onClick={() => set({ nodeIds: v.nodeIds.filter((n) => n !== id) })}>
                <X aria-hidden />
              </Button>
            </li>
          ))}
        </ol>
        <div className="flex flex-wrap gap-2">
          {nodes.data
            ?.filter((n) => !v.nodeIds.includes(n.id))
            .map((n) => (
              <Button key={n.id} type="button" variant="outline" size="sm" onClick={() => set({ nodeIds: [...v.nodeIds, n.id] })}>
                Add {n.name}
              </Button>
            ))}
        </div>
      </div>
      <div className="grid gap-5 sm:grid-cols-2 lg:grid-cols-3">
        {app.multiServer && (
          <>
            <NumberField label="Fewest copies" placeholder={String(settings?.scaling.minCopies ?? "")} value={v.minCopies} onChange={(n) => set({ minCopies: number(n) })} />
            <NumberField label="Most copies" placeholder={String(settings?.scaling.maxCopies || "One per server")} value={v.maxCopies} onChange={(n) => set({ maxCopies: number(n) })} />
          </>
        )}
        <NumberField label="Memory" unit="MB" placeholder={String(settings?.limits.memoryMb ?? "")} value={v.memoryMb} onChange={(n) => set({ memoryMb: number(n) })} />
        <NumberField label="CPU" unit="millicores" placeholder={String(settings?.limits.cpuMillis ?? "")} value={v.cpuMillis} onChange={(n) => set({ cpuMillis: number(n) })} />
        <NumberField label="Healthy within" unit="seconds" placeholder={String(settings?.limits.healthTimeout ?? "")} value={v.healthTimeout} onChange={(n) => set({ healthTimeout: number(n) })} />
        <Field label="Strategy">
          {(id) => (
            <Select id={id} value={v.strategy ?? ""} onChange={(e) => set({ strategy: (e.target.value || null) as Overrides["strategy"] })}>
              <option value="">{standard(strategies[settings?.rollout.strategy as keyof typeof strategies])}</option>
              {Object.entries(strategies).map(([k, label]) => (
                <option key={k} value={k}>
                  {label}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="If a copy fails">
          {(id) => (
            <Select id={id} value={v.failurePolicy ?? ""} onChange={(e) => set({ failurePolicy: (e.target.value || null) as Overrides["failurePolicy"] })}>
              <option value="">{standard(policies[settings?.rollout.failurePolicy as keyof typeof policies])}</option>
              {Object.entries(policies).map(([k, label]) => (
                <option key={k} value={k}>
                  {label}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <NumberField label="Watch the canary for" unit="seconds" placeholder={String(settings?.rollout.soakSeconds ?? "")} value={v.soakSeconds} onChange={(n) => set({ soakSeconds: number(n) })} />
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Button size="sm" disabled={save.isPending}>
          Save
        </Button>
        <span className="text-muted-foreground">Empty fields follow the settings. The number of copies changes at once, the rest with the next deployment.</span>
        <ErrorText error={save.error} />
      </div>
    </form>
  )
}

export function People({ me }: { me: User }) {
  const users = useUsers()
  const update = useAction((u: Account) => api("PATCH", `/users/${u.id}`, { isAdmin: u.isAdmin, disabled: u.disabled }))
  return (
    <>
      <PageTitle description="Everyone with an account, and the organisations they share projects in.">People</PageTitle>
      <Card>
        <CardHeader title="Accounts" />
        <ul className={`mt-5 ${list}`}>
          {users.data?.map((u) => (
            <li key={u.id}>
              <span className="min-w-40 flex-1">
                <span className="block font-medium">{u.name}</span>
                <span className="block text-muted-foreground">{u.email}</span>
              </span>
              {u.isAdmin && <Badge>Administrator</Badge>}
              {u.disabled && <Badge variant="bad">Disabled</Badge>}
              <span className="text-muted-foreground">{u.id === me.id ? "You" : `Signed in ${ago(u.lastLogin)}`}</span>
              {u.id !== me.id && (
                <span className="flex gap-2">
                  <Button variant="outline" size="sm" disabled={update.isPending} onClick={() => update.mutate({ ...u, isAdmin: !u.isAdmin })}>
                    {u.isAdmin ? "Remove admin" : "Make admin"}
                  </Button>
                  <Button variant="outline" size="sm" disabled={update.isPending} onClick={() => update.mutate({ ...u, disabled: !u.disabled })}>
                    {u.disabled ? "Enable" : "Disable"}
                  </Button>
                </span>
              )}
            </li>
          ))}
        </ul>
        <div className="px-6 pb-4 empty:hidden">
          <ErrorText error={users.error ?? update.error} />
        </div>
      </Card>
      <Orgs />
    </>
  )
}

function Orgs() {
  const orgs = useOrgs()
  const users = useUsers()
  const [name, setName] = useState("")
  const add = useAction(
    () => api("POST", "/orgs", { name }),
    () => setName(""),
  )
  const remove = useAction((o: Org) => api("DELETE", `/orgs/${o.id}`))
  const join = useAction((v: { org: string; user: string }) => api("PUT", `/orgs/${v.org}/members/${v.user}`, { role: "member" }))
  const leave = useAction((v: { org: string; user: string }) => api("DELETE", `/orgs/${v.org}/members/${v.user}`))
  return (
    <Card>
      <CardHeader title="Organisations" description="Members share their organisation's projects and names." />
      <ul className={`mt-5 ${list}`}>
        {orgs.data?.map((o) => (
          <li key={o.id}>
            <span className="font-medium">{o.name}</span>
            <span className="flex min-w-40 flex-1 flex-wrap gap-2">
              {o.members.map((m) => (
                <Badge key={m.userId}>
                  {m.name}
                  <button className="ml-1.5 hover:text-foreground" aria-label={`Remove ${m.name}`} onClick={() => leave.mutate({ org: o.id, user: m.userId })}>
                    ×
                  </button>
                </Badge>
              ))}
            </span>
            <Select className="h-8 w-40" aria-label={`Add someone to ${o.name}`} value="" onChange={(e) => join.mutate({ org: o.id, user: e.target.value })}>
              <option value="">Add someone…</option>
              {users.data
                ?.filter((u) => !o.members.some((m) => m.userId === u.id))
                .map((u) => (
                  <option key={u.id} value={u.id}>
                    {u.name}
                  </option>
                ))}
            </Select>
            <Confirm variant="outline" size="sm" title={`Delete ${o.name}?`} text="That only works once it owns no projects." action="Delete organisation" onConfirm={() => remove.mutate(o)}>
              Delete
            </Confirm>
          </li>
        ))}
      </ul>
      <AddRow button="Add organisation" busy={add.isPending} error={orgs.error ?? add.error ?? remove.error ?? join.error ?? leave.error} onSubmit={() => add.mutate()}>
        <Input className="max-w-64" required aria-label="Organisation name" placeholder="Organisation name" value={name} onChange={(e) => setName(e.target.value)} />
      </AddRow>
    </Card>
  )
}

export function Names() {
  const grants = useQuery({ queryKey: ["grants"], queryFn: () => api<Grant[]>("GET", "/grants") })
  const users = useUsers()
  const orgs = useOrgs()
  const [pattern, setPattern] = useState("")
  const [holder, setHolder] = useState("")
  const add = useAction(
    () => {
      const [kind, id] = holder.split(":")
      return api("POST", "/grants", { pattern, [kind === "org" ? "orgId" : "userId"]: id })
    },
    () => setPattern(""),
  )
  const remove = useAction((id: string) => api("DELETE", `/grants/${id}`))

  const reserved = useQuery({ queryKey: ["reserved"], queryFn: () => api<{ label: string }[]>("GET", "/reserved") })
  const [label, setLabel] = useState("")
  const reserve = useAction(
    () => api("POST", "/reserved", { label }),
    () => setLabel(""),
  )
  const release = useAction((l: string) => api("DELETE", `/reserved/${l}`))
  return (
    <>
      <PageTitle description="Which addresses people may give their projects.">Names</PageTitle>
      <Card>
        <CardHeader title="Permissions" description="Allow an exact name such as blog, a prefix such as team-*, or * for any name. Administrators may use any name for their own projects." />
        <ul className={`mt-5 ${list}`}>
          {grants.data?.map((g) => (
            <li key={g.id}>
              <span className="font-medium">{g.holder}</span>
              {g.orgId && <Badge>Organisation</Badge>}
              <code className="flex-1">{g.pattern}</code>
              <Button variant="outline" size="sm" onClick={() => remove.mutate(g.id)}>
                Withdraw
              </Button>
            </li>
          ))}
        </ul>
        {grants.data?.length === 0 && <div className="h-5" />}
        <AddRow button="Allow" busy={add.isPending} error={grants.error ?? add.error ?? remove.error} onSubmit={() => add.mutate()}>
          <Select className="max-w-56" aria-label="Who" required value={holder} onChange={(e) => setHolder(e.target.value)}>
            <option value="">Who…</option>
            {users.data?.map((u) => (
              <option key={u.id} value={`user:${u.id}`}>
                {u.name}
              </option>
            ))}
            {orgs.data?.map((o) => (
              <option key={o.id} value={`org:${o.id}`}>
                {o.name} (organisation)
              </option>
            ))}
          </Select>
          <Input className="max-w-56" required aria-label="Name or pattern" placeholder="team-*" value={pattern} onChange={(e) => setPattern(e.target.value)} />
        </AddRow>
      </Card>
      <Card>
        <CardHeader title="Reserved names" description="Nobody can use these, administrators included." />
        <CardBody className="flex-row flex-wrap gap-2">
          {reserved.data?.map((n) => (
            <Badge key={n.label}>
              {n.label}
              <button className="ml-1.5 hover:text-foreground" aria-label={`Release ${n.label}`} onClick={() => release.mutate(n.label)}>
                ×
              </button>
            </Badge>
          ))}
        </CardBody>
        <AddRow button="Reserve" busy={reserve.isPending} error={reserved.error ?? reserve.error ?? release.error} onSubmit={() => reserve.mutate()}>
          <Input className="max-w-56" required aria-label="Name to reserve" placeholder="Name" value={label} onChange={(e) => setLabel(e.target.value)} />
        </AddRow>
      </Card>
    </>
  )
}
