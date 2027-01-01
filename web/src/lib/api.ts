export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message)
  }
}

export async function api<T = void>(method: string, path: string, body?: unknown): Promise<T> {
  const isFile = body instanceof Blob
  const res = await fetch(`/api${path}`, {
    method,
    headers: body === undefined || isFile ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : isFile ? body : JSON.stringify(body),
  })
  if (!res.ok) {
    const data = (await res.json().catch(() => null)) as { error?: string } | null
    throw new ApiError(res.status, data?.error ?? `The server answered ${res.status}`)
  }
  return (res.status === 204 ? undefined : await res.json()) as T
}

export interface User {
  id: string
  name: string
  email: string | null
  isAdmin: boolean
}

/** What a project's owner decides. Everything else is up to administrators. */
export interface Settings {
  name: string
  subdomain: string
  gitUrl: string | null
  gitBranch: string | null
  githubRepoId: number | null
  autoDeploy: boolean
  /** Empty or 0 lets Harbour work it out, here and below. */
  dockerfilePath: string
  folder: string
  startCommand: string
  containerPort: number
  healthPath: string
  multiServer: boolean
}

export type SourceType = "github" | "git" | "zip"

export interface Overrides {
  memoryMb: number | null
  cpuMillis: number | null
  healthTimeout: number | null
  strategy: "sequential" | "canary" | null
  soakSeconds: number | null
  failurePolicy: "abort" | "rollback" | null
  minCopies: number | null
  maxCopies: number | null
  nodeIds: string[]
}

export interface App extends Settings {
  id: string
  owner: string
  ownerUserId: string | null
  hostname: string
  url: string
  sourceType: SourceType
  hasGitToken: boolean
  deleting: boolean
  /** When the picture was taken, or null without one. */
  screenshot: number | null
  live: { nodeId: string; nodeName: string; deploymentId: string; number: number }[]
  last: Pick<Deployment, "id" | "number" | "status" | "trigger" | "commitSha" | "commitMessage" | "framework" | "createdAt"> | null
  overrides?: Overrides
}

export interface Scale {
  copies: {
    copy: number
    server: string
    offline: boolean
    number: number
    memoryMb: number
    cpuMillis: number
    usedMemoryMb: number | null
    usedCpuMillis: number | null
  }[]
  /** For administrators. */
  events?: { id: string; status: string; reason: string; error: string | null; createdAt: string }[]
}

export interface Deployment {
  id: string
  appId: string
  number: number
  kind: "deploy" | "redeploy" | "teardown"
  trigger: string
  triggeredBy: string | null
  commitSha: string | null
  commitMessage: string | null
  imageDigest: string | null
  /** What the source was detected as, such as Next.js. */
  framework: string | null
  status: string
  error: string | null
  createdAt: string
  startedAt: string | null
  finishedAt: string | null
}

export interface Step {
  id: string
  kind: string
  node: string | null
  state: string
  error: string | null
  startedAt: string | null
  finishedAt: string | null
}

export interface Node {
  id: string
  name: string
  advertiseAddr: string | null
  isBuilder: boolean
  lastSeenAt: string | null
  online: boolean
  acceptsApps: boolean
  apps: number
}

export interface GitHub {
  configured: boolean
  login: string | null
  installUrl?: string
}

export interface Org {
  id: string
  name: string
  members: { userId: string; name: string; role: string }[]
}

export function when(iso: string | null) {
  return iso ? new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : "never"
}

const units: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 31_536_000],
  ["month", 2_592_000],
  ["day", 86_400],
  ["hour", 3600],
  ["minute", 60],
]
const relative = new Intl.RelativeTimeFormat(undefined, { numeric: "auto", style: "short" })

export function ago(iso: string | null) {
  if (!iso) return "never"
  const seconds = (Date.now() - new Date(iso).getTime()) / 1000
  const [unit, size] = units.find(([, s]) => seconds >= s) ?? ["second", 1]
  return unit === "second" ? "just now" : relative.format(-Math.floor(seconds / size), unit)
}

export function duration(from: string | null, to: string | null) {
  if (!from) return ""
  const s = Math.max(0, Math.round(((to ? new Date(to).getTime() : Date.now()) - new Date(from).getTime()) / 1000))
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`
}
