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

export interface Settings {
  name: string
  subdomain: string
  gitUrl: string | null
  gitBranch: string | null
  githubRepoId: number | null
  autoDeploy: boolean
  dockerfilePath: string
  containerPort: number
  memoryMb: number
  cpuMillis: number
  strategy: "sequential" | "canary"
  soakSeconds: number
  failurePolicy: "abort" | "rollback"
  healthPath: string
  healthTimeout: number
  nodeIds: string[]
}

export type SourceType = "github" | "git" | "zip"

export interface App extends Settings {
  id: string
  hostname: string
  url: string
  sourceType: SourceType
  hasGitToken: boolean
  deleting: boolean
  live: { nodeId: string; nodeName: string; deploymentId: string; number: number }[]
  lastStatus: string | null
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
}

export interface Org {
  id: string
  name: string
  members: { userId: string; name: string; role: string }[]
}

export function when(iso: string | null) {
  return iso ? new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : "never"
}
