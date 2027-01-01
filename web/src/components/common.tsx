import { useMutation, useQueryClient } from "@tanstack/react-query"
import { type ReactNode, useId } from "react"

import { cn } from "@/lib/utils"

type Tone = "neutral" | "good" | "busy" | "bad"

const statuses: Record<string, [string, Tone]> = {
  queued: ["Queued", "neutral"],
  fetching: ["Fetching source", "busy"],
  building: ["Building", "busy"],
  rolling_out: ["Rolling out", "busy"],
  rolling_back: ["Rolling back", "busy"],
  succeeded: ["Ready", "good"],
  failed: ["Failed", "bad"],
  rolled_back: ["Rolled back", "bad"],
  cancelled: ["Cancelled", "neutral"],
  superseded: ["Skipped for a newer one", "neutral"],
  pending: ["Waiting", "neutral"],
  ready: ["Waiting for server", "busy"],
  running: ["Running", "busy"],
  skipped: ["Skipped", "neutral"],
  done: ["Done", "good"],
  deleting: ["Deleting", "busy"],
}

const dots: Record<Tone, string> = {
  neutral: "bg-muted-foreground/40",
  good: "bg-good",
  busy: "bg-busy animate-pulse",
  bad: "bg-destructive",
}

export function Dot({ tone, children }: { tone: Tone; children: ReactNode }) {
  return (
    <span className="inline-flex shrink-0 items-center gap-2 text-sm whitespace-nowrap">
      <span className={cn("size-2 rounded-full", dots[tone])} aria-hidden />
      {children}
    </span>
  )
}

export function Status({ value }: { value: string | null | undefined }) {
  const [label, tone] = statuses[value ?? ""] ?? ["Not deployed", "neutral"]
  return <Dot tone={tone}>{label}</Dot>
}

export function ErrorText({ error }: { error: unknown }) {
  if (!error) return null
  return (
    <p role="alert" className="text-sm break-words text-destructive">
      {error instanceof Error ? error.message : String(error)}
    </p>
  )
}

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: (id: string) => ReactNode }) {
  const id = useId()
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={id} className="text-sm font-medium">
        {label}
      </label>
      {children(id)}
      {hint && <p className="text-[13px] text-muted-foreground">{hint}</p>}
    </div>
  )
}

export function PageTitle({ children, description, action }: { children: ReactNode; description?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-4">
      <div className="min-w-0 space-y-1">
        <h1 className="text-2xl font-semibold tracking-tight break-words">{children}</h1>
        {description && <div className="text-sm text-muted-foreground">{description}</div>}
      </div>
      {action && <div className="flex flex-wrap items-center gap-2">{action}</div>}
    </div>
  )
}

export function Empty({ title, art, children }: { title: string; art?: ReactNode; children?: ReactNode }) {
  return (
    <div className="flex flex-col items-center gap-3 rounded-xl border border-dashed px-6 py-16 text-center">
      {art}
      <p className={cn("font-medium", art && "mt-3 text-lg")}>{title}</p>
      <div className="flex max-w-md flex-col items-center gap-4 text-sm text-muted-foreground">{children}</div>
    </div>
  )
}

/** Rows inside a card, divided by lines. */
export const list = "divide-y border-t empty:hidden [&>li]:flex [&>li]:flex-wrap [&>li]:items-center [&>li]:gap-x-4 [&>li]:gap-y-2 [&>li]:px-6 [&>li]:py-3 [&>li]:text-sm"

/** A write that refreshes everything on screen when it succeeds. */
export function useAction<V = void, R = unknown>(run: (value: V) => Promise<R>, done?: (result: R) => void) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: run,
    onSuccess: async (result) => {
      done?.(result)
      await client.invalidateQueries()
    },
  })
}
