import { useMutation, useQueryClient } from "@tanstack/react-query"
import { type ReactNode, useId } from "react"

import { Badge } from "@/components/ui/badge"

const statuses: Record<string, [string, "neutral" | "good" | "busy" | "bad"]> = {
  queued: ["Queued", "neutral"],
  fetching: ["Fetching source", "busy"],
  building: ["Building", "busy"],
  rolling_out: ["Rolling out", "busy"],
  rolling_back: ["Rolling back", "busy"],
  succeeded: ["Succeeded", "good"],
  failed: ["Failed", "bad"],
  rolled_back: ["Rolled back", "bad"],
  cancelled: ["Cancelled", "neutral"],
  superseded: ["Skipped for a newer one", "neutral"],
  pending: ["Waiting", "neutral"],
  ready: ["Waiting for server", "busy"],
  running: ["Running", "busy"],
  skipped: ["Skipped", "neutral"],
}

export function Status({ value }: { value: string | null }) {
  const [label, variant] = statuses[value ?? ""] ?? ["Not deployed", "neutral"]
  return <Badge variant={variant}>{label}</Badge>
}

export function ErrorText({ error }: { error: unknown }) {
  if (!error) return null
  return (
    <p role="alert" className="text-sm text-destructive">
      {error instanceof Error ? error.message : String(error)}
    </p>
  )
}

export function Field({ label, hint, children }: { label: string; hint?: string; children: (id: string) => ReactNode }) {
  const id = useId()
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={id} className="text-sm font-medium">
        {label}
      </label>
      {children(id)}
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  )
}

export function PageTitle({ children, action }: { children: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <h1 className="min-w-0 text-2xl font-semibold tracking-tight break-words">{children}</h1>
      {action}
    </div>
  )
}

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
