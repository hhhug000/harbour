import { useQuery } from "@tanstack/react-query"
import { useState } from "react"

import { ErrorText, Field, PageTitle, useAction } from "@/components/common"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardDescription, CardTitle } from "@/components/ui/card"
import { Input, Select } from "@/components/ui/input"
import { api, type Node, type Org, type User, when } from "@/lib/api"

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

const row = "flex flex-wrap items-center gap-3 py-2 text-sm"

export function Admin({ me }: { me: User }) {
  if (!me.isAdmin) return <p>Only administrators can see this page.</p>
  return (
    <>
      <PageTitle>Admin</PageTitle>
      <Servers />
      <Users me={me} />
      <Orgs />
      <Grants />
      <ReservedNames />
    </>
  )
}

function Servers() {
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: () => api<Node[]>("GET", "/nodes"), refetchInterval: 5000 })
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
  const builder = useAction((n: Node) => api("PATCH", `/nodes/${n.id}`, { isBuilder: !n.isBuilder }))
  const remove = useAction((n: Node) => api("DELETE", `/nodes/${n.id}`))
  return (
    <Card>
      <CardTitle>Servers</CardTitle>
      <ul className="flex flex-col divide-y empty:hidden">
        {nodes.data?.map((n) => (
          <li key={n.id} className={row}>
            <span className="font-medium">{n.name}</span>
            <Badge variant={n.online ? "good" : "bad"}>{n.online ? "Online" : `Last seen ${when(n.lastSeenAt)}`}</Badge>
            <span className="text-muted-foreground">{n.advertiseAddr}</span>
            <label className="ml-auto flex items-center gap-2">
              <input type="checkbox" checked={n.isBuilder} onChange={() => builder.mutate(n)} /> Builds images
            </label>
            <Button
              variant="outline"
              size="sm"
              onClick={() => window.confirm(`Replace the token of ${n.name}? Its agent stops working until you give it the new one.`) && rotate.mutate(n)}
            >
              New token
            </Button>
            <Button variant="outline" size="sm" onClick={() => window.confirm(`Remove ${n.name}?`) && remove.mutate(n)}>
              Remove
            </Button>
          </li>
        ))}
      </ul>
      {token && (
        <div className="flex flex-col gap-2 rounded-md bg-muted p-3 text-sm">
          <p>
            Token for {token.name}. Set it as HARBOUR_NODE_TOKEN in that server's agent stack. It is not shown again.
          </p>
          <code className="break-all select-all">{token.value}</code>
        </div>
      )}
      <form
        className="flex flex-wrap items-end gap-3"
        onSubmit={(e) => {
          e.preventDefault()
          add.mutate()
        }}
      >
        <Field label="Server name">
          {(id) => <Input id={id} required placeholder="server-1" value={name} onChange={(e) => setName(e.target.value)} />}
        </Field>
        <Button variant="outline" disabled={add.isPending}>
          Add server
        </Button>
      </form>
      <ErrorText error={nodes.error ?? add.error ?? rotate.error ?? builder.error ?? remove.error} />
    </Card>
  )
}

function Users({ me }: { me: User }) {
  const users = useQuery({ queryKey: ["users"], queryFn: () => api<Account[]>("GET", "/users") })
  const update = useAction((u: Account) => api("PATCH", `/users/${u.id}`, { isAdmin: u.isAdmin, disabled: u.disabled }))
  return (
    <Card>
      <CardTitle>People</CardTitle>
      <ul className="flex flex-col divide-y">
        {users.data?.map((u) => (
          <li key={u.id} className={row}>
            <span className="font-medium">{u.name}</span>
            <span className="text-muted-foreground">{u.email}</span>
            {u.isAdmin && <Badge>Administrator</Badge>}
            {u.disabled && <Badge variant="bad">Disabled</Badge>}
            {u.id !== me.id && (
              <span className="ml-auto flex gap-2">
                <Button variant="outline" size="sm" onClick={() => update.mutate({ ...u, isAdmin: !u.isAdmin })}>
                  {u.isAdmin ? "Remove admin" : "Make admin"}
                </Button>
                <Button variant="outline" size="sm" onClick={() => update.mutate({ ...u, disabled: !u.disabled })}>
                  {u.disabled ? "Enable" : "Disable"}
                </Button>
              </span>
            )}
          </li>
        ))}
      </ul>
      <ErrorText error={users.error ?? update.error} />
    </Card>
  )
}

function Orgs() {
  const orgs = useQuery({ queryKey: ["orgs"], queryFn: () => api<Org[]>("GET", "/orgs") })
  const users = useQuery({ queryKey: ["users"], queryFn: () => api<Account[]>("GET", "/users") })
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
      <CardTitle>Organisations</CardTitle>
      <CardDescription>Members share their organisation's apps and name permissions.</CardDescription>
      <ul className="flex flex-col divide-y empty:hidden">
        {orgs.data?.map((o) => (
          <li key={o.id} className={row}>
            <span className="font-medium">{o.name}</span>
            {o.members.map((m) => (
              <Badge key={m.userId}>
                {m.name}
                <button className="ml-1.5" aria-label={`Remove ${m.name}`} onClick={() => leave.mutate({ org: o.id, user: m.userId })}>
                  ×
                </button>
              </Badge>
            ))}
            <Select
              className="ml-auto h-8 w-40"
              aria-label={`Add someone to ${o.name}`}
              value=""
              onChange={(e) => join.mutate({ org: o.id, user: e.target.value })}
            >
              <option value="">Add someone…</option>
              {users.data
                ?.filter((u) => !o.members.some((m) => m.userId === u.id))
                .map((u) => (
                  <option key={u.id} value={u.id}>
                    {u.name}
                  </option>
                ))}
            </Select>
            <Button variant="outline" size="sm" onClick={() => window.confirm(`Delete ${o.name}?`) && remove.mutate(o)}>
              Delete
            </Button>
          </li>
        ))}
      </ul>
      <form
        className="flex flex-wrap items-end gap-3"
        onSubmit={(e) => {
          e.preventDefault()
          add.mutate()
        }}
      >
        <Field label="Organisation name">{(id) => <Input id={id} required value={name} onChange={(e) => setName(e.target.value)} />}</Field>
        <Button variant="outline">Add organisation</Button>
      </form>
      <ErrorText error={orgs.error ?? add.error ?? remove.error ?? join.error ?? leave.error} />
    </Card>
  )
}

function Grants() {
  const grants = useQuery({ queryKey: ["grants"], queryFn: () => api<Grant[]>("GET", "/grants") })
  const users = useQuery({ queryKey: ["users"], queryFn: () => api<Account[]>("GET", "/users") })
  const orgs = useQuery({ queryKey: ["orgs"], queryFn: () => api<Org[]>("GET", "/orgs") })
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
  return (
    <Card>
      <CardTitle>Who may use which names</CardTitle>
      <CardDescription>
        Use an exact name such as blog, a prefix such as team-*, or * for any name. Administrators may use any name for their own apps.
      </CardDescription>
      <ul className="flex flex-col divide-y empty:hidden">
        {grants.data?.map((g) => (
          <li key={g.id} className={row}>
            <span className="font-medium">{g.holder}</span>
            {g.orgId && <Badge>Organisation</Badge>}
            <code>{g.pattern}</code>
            <Button className="ml-auto" variant="outline" size="sm" onClick={() => remove.mutate(g.id)}>
              Withdraw
            </Button>
          </li>
        ))}
      </ul>
      <form
        className="flex flex-wrap items-end gap-3"
        onSubmit={(e) => {
          e.preventDefault()
          add.mutate()
        }}
      >
        <Field label="Who">
          {(id) => (
            <Select id={id} required value={holder} onChange={(e) => setHolder(e.target.value)}>
              <option value="">Choose…</option>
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
          )}
        </Field>
        <Field label="Name or pattern">
          {(id) => <Input id={id} required placeholder="team-*" value={pattern} onChange={(e) => setPattern(e.target.value)} />}
        </Field>
        <Button variant="outline">Allow</Button>
      </form>
      <ErrorText error={grants.error ?? add.error ?? remove.error} />
    </Card>
  )
}

function ReservedNames() {
  const names = useQuery({ queryKey: ["reserved"], queryFn: () => api<{ label: string }[]>("GET", "/reserved") })
  const [label, setLabel] = useState("")
  const add = useAction(
    () => api("POST", "/reserved", { label }),
    () => setLabel(""),
  )
  const remove = useAction((l: string) => api("DELETE", `/reserved/${l}`))
  return (
    <Card>
      <CardTitle>Reserved names</CardTitle>
      <CardDescription>Nobody can use these, administrators included.</CardDescription>
      <div className="flex flex-wrap gap-2">
        {names.data?.map((n) => (
          <Badge key={n.label}>
            {n.label}
            <button className="ml-1.5" aria-label={`Release ${n.label}`} onClick={() => remove.mutate(n.label)}>
              ×
            </button>
          </Badge>
        ))}
      </div>
      <form
        className="flex flex-wrap items-end gap-3"
        onSubmit={(e) => {
          e.preventDefault()
          add.mutate()
        }}
      >
        <Field label="Name">{(id) => <Input id={id} required value={label} onChange={(e) => setLabel(e.target.value)} />}</Field>
        <Button variant="outline">Reserve</Button>
      </form>
      <ErrorText error={names.error ?? add.error ?? remove.error} />
    </Card>
  )
}
