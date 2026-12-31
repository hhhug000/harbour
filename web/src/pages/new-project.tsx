import { useQuery } from "@tanstack/react-query"
import { Check, ChevronDown, ChevronRight, FileArchive, FolderGit2, GitBranch, Lock, Rocket, Search, Upload } from "lucide-react"
import { type FormEvent, type ReactNode, useEffect, useRef, useState } from "react"
import { useNavigate, useSearchParams } from "react-router"

import { ErrorText, Field, useAction } from "@/components/common"
import { AddressInput, AutoDeploySwitch, BranchField, BuildFields, defaults, MultiServerSwitch, type Repo, useRepos } from "@/components/project-form"
import { Button } from "@/components/ui/button"
import { Card, CardBody, CardFooter } from "@/components/ui/card"
import { Input, Select } from "@/components/ui/input"
import { api, type GitHub, type Org, type Settings, type SourceType } from "@/lib/api"
import { type Draft, forgetDraft, keepDraft, savedDraft } from "@/lib/draft"
import { cn } from "@/lib/utils"

const steps = ["name", "source", "code", "deploy"] as const
type Step = (typeof steps)[number]
const labels: Record<Step, string> = { name: "Name", source: "Source", code: "Code", deploy: "Deploy" }

const sources = [
  ["github", "GitHub", "Pick one of your repositories", FolderGit2],
  ["git", "Git URL", "Any repository over HTTPS", GitBranch],
  ["zip", "ZIP file", "Upload it from your computer", FileArchive],
] as const

const row =
  "flex w-full items-center gap-4 text-left text-sm transition-colors outline-none hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:ring-inset disabled:pointer-events-none disabled:opacity-50"

/** Asks one thing at a time. The step is in the address, so Back works. */
export function NewProject() {
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const [draft, setDraft] = useState<Draft>(() => savedDraft() ?? { name: "", custom: null, subdomain: "", org: "" })
  const [value, setValue] = useState<Settings>(defaults)
  const [source, setSource] = useState<SourceType | null>(() => (savedDraft() ? "github" : null))
  const [token, setToken] = useState("")
  const [repo, setRepo] = useState<Repo | null>(null)
  const [zip, setZip] = useState<File | null>(null)
  const [env, setEnv] = useState("")
  // Set once the project exists, so that a second try does not create another.
  const [created, setCreated] = useState<{ id: string; variables: string[] } | null>(null)
  useEffect(forgetDraft, [])

  const hasCode = source === "github" ? !!repo : source === "git" ? !!value.gitUrl : !!zip
  const reachable = !draft.subdomain ? 0 : !source ? 1 : !hasCode ? 2 : 3
  const asked = steps.indexOf(params.get("step") as Step)
  const index = Math.min(Math.max(asked, 0), reachable)
  const go = (step: Step) => setParams({ step })

  const deploy = useAction(
    async () => {
      const settings = { ...value, name: draft.name, subdomain: draft.subdomain }
      const variables = parseEnv(env)
      let project = created
      if (project) {
        await api("PUT", `/apps/${project.id}`, { ...settings, gitToken: token })
      } else {
        const { id } = await api<{ id: string }>("POST", "/apps", { ...settings, sourceType: source, gitToken: token, orgId: draft.org || null })
        project = { id, variables: [] }
        setCreated(project)
        setDraft((d) => ({ ...d, custom: d.subdomain }))
      }
      const names = Object.keys(variables)
      const remove = project.variables.filter((n) => !names.includes(n))
      if (names.length || remove.length) {
        await api("PATCH", `/apps/${project.id}/env`, { set: variables, remove })
        setCreated({ id: project.id, variables: names })
      }
      const { id } = await (source === "zip"
        ? api<{ id: string }>("POST", `/apps/${project.id}/upload`, zip)
        : api<{ id: string }>("POST", `/apps/${project.id}/deploy`))
      return `/projects/${project.id}/deployments/${id}`
    },
    (path) => navigate(path, { replace: true }),
  )

  return (
    <div className="mx-auto flex w-full max-w-xl flex-col gap-8 sm:pt-6">
      <Progress index={index} reachable={deploy.isPending ? -1 : reachable} go={go} />
      <div key={index} className="animate-in duration-300 fade-in slide-in-from-bottom-2 motion-reduce:animate-none">
        {steps[index] === "name" && (
          <NameStep
            draft={draft}
            setDraft={setDraft}
            owned={created ? draft.subdomain : null}
            next={(subdomain) => {
              setDraft({ ...draft, name: draft.name.trim(), subdomain })
              go("source")
            }}
          />
        )}
        {steps[index] === "source" && (
          <SourceStep
            source={source}
            fixed={!!created}
            back={() => go("name")}
            choose={(s) => {
              if (s !== source) {
                setValue({ ...value, gitUrl: null, githubRepoId: null, gitBranch: null })
                setRepo(null)
                setZip(null)
                setToken("")
              }
              setSource(s)
              go("code")
            }}
          />
        )}
        {steps[index] === "code" && source === "github" && (
          <RepoStep
            repo={repo}
            back={() => go("source")}
            next={() => go("deploy")}
            leaving={() => keepDraft(draft)}
            choose={(r) => {
              if (r.id !== repo?.id) setValue({ ...value, githubRepoId: r.id, gitBranch: r.defaultBranch })
              setRepo(r)
              go("deploy")
            }}
          />
        )}
        {steps[index] === "code" && source === "git" && (
          <GitStep
            url={value.gitUrl ?? ""}
            token={token}
            back={() => go("source")}
            next={(gitUrl, t) => {
              setValue({ ...value, gitUrl })
              setToken(t)
              go("deploy")
            }}
          />
        )}
        {steps[index] === "code" && source === "zip" && (
          <ZipStep
            file={zip}
            back={() => go("source")}
            next={() => go("deploy")}
            choose={(f) => {
              setZip(f)
              go("deploy")
            }}
          />
        )}
        {steps[index] === "deploy" && source && (
          <DeployStep
            draft={draft}
            source={source}
            code={source === "github" ? repo!.fullName : source === "git" ? value.gitUrl!.replace(/^https:\/\//, "") : zip!.name}
            value={value}
            onChange={setValue}
            env={env}
            onEnv={setEnv}
            go={go}
            pending={deploy.isPending}
            error={deploy.error}
            deploy={() => deploy.mutate()}
          />
        )}
      </div>
    </div>
  )
}

function Progress({ index, reachable, go }: { index: number; reachable: number; go: (step: Step) => void }) {
  return (
    <nav aria-label="Setup">
      <ol className="grid grid-cols-4 gap-2">
        {steps.map((s, i) => (
          <li key={s}>
            <button
              type="button"
              disabled={i > reachable || i === index}
              aria-current={i === index ? "step" : undefined}
              onClick={() => go(s)}
              className="group w-full space-y-2 rounded-sm text-left outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
            >
              <span className={cn("block h-1 rounded-full transition-colors duration-300", i <= index ? "bg-foreground" : "bg-border")} />
              <span
                className={cn(
                  "flex items-center gap-1 text-[13px] group-enabled:cursor-pointer group-enabled:group-hover:text-foreground",
                  i === index ? "font-medium" : "text-muted-foreground",
                )}
              >
                {labels[s]}
                {i < index && <Check className="size-3.5" aria-label="done" />}
              </span>
            </button>
          </li>
        ))}
      </ol>
    </nav>
  )
}

function Heading({ children, hint }: { children: ReactNode; hint: ReactNode }) {
  return (
    <header className="mb-6 space-y-1.5">
      <h1 className="text-2xl font-semibold tracking-tight">{children}</h1>
      <p className="text-sm text-muted-foreground">{hint}</p>
    </header>
  )
}

function Footer({ back, children }: { back?: () => void; children?: ReactNode }) {
  return (
    <CardFooter>
      {back && (
        <Button type="button" variant="ghost" className="-ml-3" onClick={back}>
          Back
        </Button>
      )}
      <div className="ml-auto flex items-center gap-3">{children}</div>
    </CardFooter>
  )
}

const slug = (name: string) =>
  name
    .normalize("NFKD")
    .replace(/\p{M}/gu, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+/, "")
    .slice(0, 50)
    .replace(/-+$/, "")

function useSettled(value: string) {
  const [settled, setSettled] = useState(value)
  useEffect(() => {
    const timer = setTimeout(() => setSettled(value), 250)
    return () => clearTimeout(timer)
  }, [value])
  return settled
}

interface NameProps {
  draft: Draft
  setDraft: (draft: Draft) => void
  /** The address this project already has. */
  owned: string | null
  next: (subdomain: string) => void
}

function NameStep({ draft, setDraft, owned, next }: NameProps) {
  const orgs = useQuery({ queryKey: ["orgs"], queryFn: () => api<Org[]>("GET", "/orgs") })
  const wanted = draft.custom ?? slug(draft.name)
  const settled = useSettled(wanted)
  const check = useQuery({
    queryKey: ["name", settled, draft.org],
    queryFn: () => api<{ problem: string; suggestion: string }>("GET", `/names/${encodeURIComponent(settled)}${draft.org ? `?org=${draft.org}` : ""}`),
    enabled: settled !== "" && settled !== owned,
    staleTime: 0,
  })
  const answer = wanted === "" ? undefined : wanted === owned ? { problem: "", suggestion: "" } : wanted === settled ? check.data : undefined
  // A generated address moves on to one that is free; a typed one is kept.
  const address = draft.custom === null && answer?.problem && answer.suggestion ? answer.suggestion : wanted
  const free = !!answer && (!answer.problem || address !== wanted)
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        if (free && draft.name.trim()) next(address)
      }}
    >
      <Heading hint="You can change both later.">What is your project called?</Heading>
      <Card>
        <CardBody>
          <Field label="Name">
            {(id) => (
              <Input
                id={id}
                required
                autoFocus
                autoComplete="off"
                maxLength={100}
                placeholder="My project"
                className="h-11 text-base"
                value={draft.name}
                onChange={(e) => setDraft({ ...draft, name: e.target.value })}
              />
            )}
          </Field>
          <Field
            label="Address"
            hint={
              <span className="flex min-h-5 flex-wrap items-center gap-x-2" aria-live="polite">
                {free ? (
                  <>
                    <Check className="size-3.5 text-good" aria-hidden /> Available
                  </>
                ) : answer ? (
                  <>
                    <span className="text-destructive">{answer.problem}.</span>
                    {answer.suggestion && (
                      <button type="button" className="font-medium text-foreground underline underline-offset-2" onClick={() => setDraft({ ...draft, custom: answer.suggestion })}>
                        Use {answer.suggestion}
                      </button>
                    )}
                  </>
                ) : check.error ? (
                  <ErrorText error={check.error} />
                ) : wanted ? (
                  "Checking…"
                ) : draft.name ? (
                  "Type an address for your project."
                ) : (
                  "Made from the name."
                )}
              </span>
            }
          >
            {(id) => <AddressInput id={id} value={address} onChange={(custom) => setDraft({ ...draft, custom })} />}
          </Field>
          {!!orgs.data?.length && (
            <Field label="Owner">
              {(id) => (
                <Select id={id} disabled={owned !== null} value={draft.org} onChange={(e) => setDraft({ ...draft, org: e.target.value })}>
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
        </CardBody>
        <Footer>
          <Button disabled={!free || !draft.name.trim()}>Continue</Button>
        </Footer>
      </Card>
    </form>
  )
}

function SourceStep({ source, fixed, choose, back }: { source: SourceType | null; fixed: boolean; choose: (s: SourceType) => void; back: () => void }) {
  const github = useQuery({ queryKey: ["github"], queryFn: () => api<GitHub>("GET", "/github") })
  return (
    <>
      <Heading hint="Harbour builds it and puts it online.">Where is your code?</Heading>
      <Card>
        <ul className="divide-y">
          {sources.map(([key, label, hint, Icon]) => {
            const missing = key === "github" && github.data?.configured === false
            return (
              <li key={key}>
                <button type="button" disabled={missing || (fixed && key !== source)} className={cn(row, "px-6 py-5")} onClick={() => choose(key)}>
                  <span className="grid size-10 shrink-0 place-items-center rounded-lg border bg-muted">
                    <Icon className="size-5" aria-hidden />
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block font-medium">{label}</span>
                    <span className="block text-muted-foreground">{missing ? "Not set up on this Harbour" : hint}</span>
                  </span>
                  {source === key ? <Check className="size-4" aria-label="chosen" /> : <ChevronRight className="size-4 text-muted-foreground" aria-hidden />}
                </button>
              </li>
            )
          })}
        </ul>
        <Footer back={back} />
      </Card>
    </>
  )
}

interface RepoProps {
  repo: Repo | null
  choose: (repo: Repo) => void
  leaving: () => void
  back: () => void
  next: () => void
}

function RepoStep({ repo, choose, leaving, back, next }: RepoProps) {
  const [search, setSearch] = useState("")
  const github = useQuery({ queryKey: ["github"], queryFn: () => api<GitHub>("GET", "/github") })
  const linked = !!github.data?.login
  const repos = useRepos(linked)
  const link = useAction(
    () => api<{ url: string }>("POST", "/github/link"),
    ({ url }) => {
      leaving()
      window.location.assign(url)
    },
  )
  const found = repos.data?.filter((r) => r.fullName.toLowerCase().includes(search.trim().toLowerCase())) ?? []
  const permit = (text: string) => (
    <a href={github.data?.installUrl} target="_blank" rel="noreferrer" className="font-medium text-foreground underline underline-offset-2">
      {text}
    </a>
  )
  if (github.data && !linked)
    return (
      <>
        <Heading hint="Harbour needs to see your repositories first. You come back here afterwards.">Link your GitHub account</Heading>
        <Card>
          <CardBody className="items-center py-12 text-center">
            <span className="grid size-12 place-items-center rounded-xl border bg-muted">
              <FolderGit2 className="size-6" aria-hidden />
            </span>
            <Button type="button" disabled={link.isPending} onClick={() => link.mutate()}>
              Link GitHub
            </Button>
            <ErrorText error={link.error} />
          </CardBody>
          <Footer back={back} />
        </Card>
      </>
    )
  return (
    <>
      <Heading hint="A push to its main branch deploys it again.">Which repository?</Heading>
      <Card>
        <div className="relative border-b">
          <Search className="pointer-events-none absolute top-1/2 left-6 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden />
          <Input
            autoFocus
            aria-label="Search repositories"
            placeholder="Search repositories…"
            className="h-12 rounded-none border-0 pl-12 focus-visible:ring-0"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>
        <ul className="h-80 divide-y overflow-y-auto">
          {found.map((r) => (
            <li key={r.id}>
              <button type="button" className={cn(row, "px-6 py-3.5")} onClick={() => choose(r)}>
                <span className="flex min-w-0 flex-1 items-center gap-2">
                  <span className="truncate font-medium">{r.fullName}</span>
                  {r.private && <Lock className="size-3.5 shrink-0 text-muted-foreground" aria-label="private" />}
                </span>
                {r.id === repo?.id ? <Check className="size-4 shrink-0" aria-label="chosen" /> : <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />}
              </button>
            </li>
          ))}
          {!found.length && (
            <li className="flex h-full flex-col items-center justify-center gap-2 px-6 text-center text-sm text-muted-foreground">
              {(github.error ?? repos.error) ? (
                <ErrorText error={github.error ?? repos.error} />
              ) : repos.isPending ? (
                "Loading your repositories…"
              ) : repos.data?.length ? (
                "No repository matches."
              ) : (
                <>
                  <p>Harbour cannot see any repositories yet.</p>
                  <p>{permit("Give it access on GitHub")}, then come back here.</p>
                </>
              )}
            </li>
          )}
        </ul>
        <Footer back={back}>
          {!!repos.data?.length && <span className="text-[13px]">Missing one? {permit("Give access on GitHub")}</span>}
          {repo && <Button onClick={next}>Continue</Button>}
        </Footer>
      </Card>
    </>
  )
}

function GitStep(props: { url: string; token: string; next: (url: string, token: string) => void; back: () => void }) {
  const [url, setUrl] = useState(props.url)
  const [token, setToken] = useState(props.token)
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        props.next(url.trim(), token)
      }}
    >
      <Heading hint="The address you would use to clone it.">Which repository?</Heading>
      <Card>
        <CardBody>
          <Field label="Repository URL">
            {(id) => (
              <Input
                id={id}
                type="url"
                required
                autoFocus
                pattern="\s*https://.+"
                title="An address that starts with https://"
                placeholder="https://example.com/team/app.git"
                className="h-11 text-base"
                value={url}
                onChange={(e) => setUrl(e.target.value)}
              />
            )}
          </Field>
          <Field label="Access token" hint="Only for private repositories. Stored encrypted.">
            {(id) => <Input id={id} type="password" autoComplete="off" placeholder="Optional" value={token} onChange={(e) => setToken(e.target.value)} />}
          </Field>
        </CardBody>
        <Footer back={props.back}>
          <Button>Continue</Button>
        </Footer>
      </Card>
    </form>
  )
}

const size = (bytes: number) => (bytes < 1 << 20 ? `${Math.max(1, Math.round(bytes / 1024))} KB` : `${(bytes / (1 << 20)).toFixed(1)} MB`)

function ZipStep({ file, choose, back, next }: { file: File | null; choose: (file: File) => void; back: () => void; next: () => void }) {
  const input = useRef<HTMLInputElement>(null)
  const [over, setOver] = useState(false)
  const [problem, setProblem] = useState("")
  const limits = useQuery({ queryKey: ["zone"], queryFn: () => api<{ maxUploadMb: number }>("GET", "/zone") })
  const most = limits.data?.maxUploadMb
  const take = (f: File | undefined) => {
    if (!f) return
    if (!/\.zip$/i.test(f.name)) setProblem(`${f.name} is not a ZIP file.`)
    else if (most && f.size > most * (1 << 20)) setProblem(`${f.name} is larger than ${most} MB.`)
    else choose(f)
  }
  return (
    <>
      <Heading hint="A ZIP of your project folder. Harbour works out how to run it.">Upload your code</Heading>
      <Card>
        <CardBody>
          <input
            ref={input}
            type="file"
            accept=".zip,application/zip"
            hidden
            onChange={(e) => {
              take(e.target.files?.[0])
              e.target.value = ""
            }}
          />
          <button
            type="button"
            onClick={() => input.current?.click()}
            onDragOver={(e) => {
              e.preventDefault()
              setOver(true)
            }}
            onDragLeave={() => setOver(false)}
            onDrop={(e) => {
              e.preventDefault()
              setOver(false)
              take(e.dataTransfer.files[0])
            }}
            className={cn(
              "flex flex-col items-center gap-3 rounded-lg border border-dashed px-6 py-14 text-center text-sm transition-colors outline-none hover:border-foreground/40 hover:bg-muted/50 focus-visible:ring-[3px] focus-visible:ring-ring/50",
              over && "border-foreground bg-muted",
            )}
          >
            <span className="pointer-events-none grid size-12 place-items-center rounded-xl border bg-muted">
              {file ? <FileArchive className="size-6" aria-hidden /> : <Upload className="size-6" aria-hidden />}
            </span>
            <span className="pointer-events-none">
              <span className="block font-medium break-all">{file ? file.name : "Drop your ZIP here, or click to choose it"}</span>
              <span className="mt-0.5 block text-muted-foreground">{file ? `${size(file.size)}. Click to choose another` : most && `Up to ${most} MB`}</span>
            </span>
          </button>
          <ErrorText error={problem} />
        </CardBody>
        <Footer back={back}>{file && <Button onClick={next}>Continue</Button>}</Footer>
      </Card>
    </>
  )
}

/** Reads the lines of a .env file. */
function parseEnv(text: string) {
  const variables: Record<string, string> = {}
  text.split(/\r?\n/).forEach((line, i) => {
    const trimmed = line.trim()
    if (!trimmed || trimmed.startsWith("#")) return
    const [, name, value] = /^(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$/.exec(trimmed) ?? []
    if (name === undefined || value === undefined) throw new Error(`Line ${i + 1} of the environment variables is not NAME=value.`)
    variables[name] = /^(["']).*\1$/.test(value) && value.length > 1 ? value.slice(1, -1) : value
  })
  return variables
}

interface DeployProps {
  draft: Draft
  source: SourceType
  code: string
  value: Settings
  onChange: (value: Settings) => void
  env: string
  onEnv: (env: string) => void
  go: (step: Step) => void
  pending: boolean
  error: unknown
  deploy: () => void
}

function DeployStep({ draft, source, code, value, onChange, env, onEnv, go, pending, error, deploy }: DeployProps) {
  const [open, setOpen] = useState(false)
  const form = useRef<HTMLFormElement>(null)
  const zone = useQuery({ queryKey: ["zone"], queryFn: () => api<{ zone: string }>("GET", "/zone") })
  const Icon = sources.find(([key]) => key === source)![3]
  const facts: [Step, ReactNode, string, string][] = [
    ["name", <span className="text-sm font-semibold uppercase">{draft.name.slice(0, 1)}</span>, draft.name, `${draft.subdomain}.${zone.data?.zone ?? ""}`],
    ["code", <Icon className="size-5" />, code, source === "zip" ? "ZIP file" : value.gitBranch ? `Branch ${value.gitBranch}` : "Default branch"],
  ]
  return (
    <form
      ref={form}
      onSubmit={(e: FormEvent) => {
        e.preventDefault()
        deploy()
      }}
      // A mistake in a closed section could not be shown.
      onInvalidCapture={() => {
        if (open) return
        setOpen(true)
        setTimeout(() => form.current?.reportValidity())
      }}
    >
      <Heading hint="Harbour works out how to build and run your code.">Ready to deploy</Heading>
      <Card>
        <ul className="divide-y">
          {facts.map(([step, icon, title, detail]) => (
            <li key={step} className="flex items-center gap-4 px-6 py-4 text-sm">
              <span className="grid size-10 shrink-0 place-items-center rounded-lg border bg-muted" aria-hidden>
                {icon}
              </span>
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium">{title}</span>
                <span className="block truncate text-muted-foreground">{detail}</span>
              </span>
              <Button type="button" variant="ghost" size="sm" disabled={pending} onClick={() => go(step)} aria-label={step === "name" ? "Change name" : "Change code"}>
                Change
              </Button>
            </li>
          ))}
        </ul>
        <button type="button" aria-expanded={open} aria-controls="advanced" className={cn(row, "border-t px-6 py-4 font-medium")} onClick={() => setOpen(!open)}>
          <span className="flex-1">Advanced</span>
          <ChevronDown className={cn("size-4 text-muted-foreground transition-transform", open && "rotate-180")} aria-hidden />
        </button>
        <div id="advanced" hidden={!open}>
          <CardBody className="border-t">
            <div className="grid gap-5 sm:grid-cols-2">
              {source !== "zip" && <BranchField value={value} onChange={onChange} source={source} />}
              <BuildFields value={value} onChange={onChange} />
            </div>
            <Field label="Environment variables" hint="One per line. You can paste a .env file. Stored encrypted.">
              {(id) => (
                <textarea
                  id={id}
                  rows={4}
                  spellCheck={false}
                  autoComplete="off"
                  placeholder="API_KEY=value"
                  className="w-full rounded-md border border-input bg-card px-3 py-2 font-mono text-[13px] outline-none placeholder:text-muted-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50"
                  value={env}
                  onChange={(e) => onEnv(e.target.value)}
                />
              )}
            </Field>
            {source === "github" && <AutoDeploySwitch value={value} onChange={onChange} />}
            <MultiServerSwitch value={value} onChange={onChange} />
          </CardBody>
        </div>
        {!!error && (
          <div className="border-t px-6 py-4">
            <ErrorText error={error} />
          </div>
        )}
        <CardFooter>
          <Button type="button" variant="ghost" className="-ml-3" disabled={pending} onClick={() => go("code")}>
            Back
          </Button>
          <Button className="px-6" disabled={pending}>
            <Rocket aria-hidden /> {!pending ? "Deploy" : source === "zip" ? "Uploading…" : "Starting…"}
          </Button>
        </CardFooter>
      </Card>
    </form>
  )
}
