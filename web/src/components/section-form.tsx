import { useQuery } from "@tanstack/react-query"
import { type ReactNode, useEffect, useState } from "react"

import { ErrorText, Field, PageTitle, useAction } from "@/components/common"
import { Button } from "@/components/ui/button"
import { Confirm } from "@/components/ui/confirm"
import { Input } from "@/components/ui/input"
import { api } from "@/lib/api"

export interface LoginProvider {
  key: string
  name: string
  type: string
  clientId: string
  clientSecret: string
  scopes: string[]
  issuer: string
  authUrl: string
  tokenUrl: string
  userinfoUrl: string
  subjectField: string
  nameField: string
  emailField: string
}

export interface AllSettings {
  general: { publicUrl: string; appsDomain: string; trustedProxies: string[]; routes: { host: string; target: string }[]; screenshots: boolean }
  login: { openSignup: boolean; sessionDays: number; idleDays: number; cliDays: number; providers: LoginProvider[] }
  rollout: { strategy: string; soakSeconds: number; failurePolicy: string; drainSeconds: number; offlineSeconds: number }
  builds: {
    registry: string
    registryUsername: string
    registryPassword: string
    registryUrl: string
    keepVersions: number
    memoryMb: number
    cpuMillis: number
    pids: number
    timeoutMinutes: number
    maxUploadMb: number
    maxSourceMb: number
    maxSourceFiles: number
    allowPrivate: string[]
  }
  limits: { memoryMb: number; cpuMillis: number; pids: number; healthTimeout: number; logMb: number }
  scaling: {
    enabled: boolean
    minCopies: number
    maxCopies: number
    maxMemoryMb: number
    maxCpuMillis: number
    cpuPercent: number
    memoryPercent: number
    upSeconds: number
    downSeconds: number
  }
  github: { appId: string; slug: string; clientId: string; clientSecret: string; webhookSecret: string; privateKey: string }
  saved: string[]
}

export type Section = Exclude<keyof AllSettings, "saved">

export const MASK = "••••••••"

export const useSettings = () => useQuery({ queryKey: ["settings"], queryFn: () => api<AllSettings>("GET", "/settings") })

/** Edits one section of the settings and saves it as a whole. */
export function SectionForm<K extends Section>({
  section,
  title,
  description,
  children,
}: {
  section: K
  title: string
  description: ReactNode
  children: (value: AllSettings[K], set: (change: Partial<AllSettings[K]>) => void) => ReactNode
}) {
  const settings = useSettings()
  const saved = settings.data?.[section]
  const [draft, setDraft] = useState<AllSettings[K] | null>(null)
  const save = useAction(() => api("PUT", `/settings/${section}`, draft), () => setDraft(null))
  const reset = useAction(() => api("DELETE", `/settings/${section}`), () => setDraft(null))
  useEffect(() => {
    if (!draft) return
    const warn = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener("beforeunload", warn)
    return () => window.removeEventListener("beforeunload", warn)
  }, [draft])
  if (!settings.data || !saved) return <ErrorText error={settings.error} />
  const value = draft ?? saved
  const own = settings.data.saved.includes(section)
  return (
    <form
      className="flex max-w-4xl flex-col gap-6"
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate()
      }}
    >
      <PageTitle description={description}>{title}</PageTitle>
      {children(value, (change) => {
        save.reset()
        setDraft({ ...value, ...change })
      })}
      <div className="sticky bottom-4 flex flex-wrap items-center gap-3 rounded-xl border bg-card px-6 py-3 shadow-sm">
        <div className="min-w-0 flex-1 text-sm text-muted-foreground">
          {save.error || reset.error ? (
            <ErrorText error={save.error ?? reset.error} />
          ) : draft ? (
            "Unsaved changes"
          ) : save.isSuccess ? (
            "Saved"
          ) : own ? (
            "Saved here. The stack's values for this page are ignored."
          ) : (
            "Using the values from the stack."
          )}
        </div>
        {own && !draft && (
          <Confirm
            variant="ghost"
            size="sm"
            title={`Reset ${title.toLowerCase()}?`}
            text="What was saved here is deleted, and the values from the stack apply again."
            action="Reset"
            onConfirm={() => reset.mutate()}
          >
            Use the stack's values
          </Confirm>
        )}
        {draft && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => {
              save.reset()
              setDraft(null)
            }}
          >
            Discard
          </Button>
        )}
        <Button size="sm" disabled={!draft || save.isPending}>
          {save.isPending ? "Saving…" : "Save"}
        </Button>
      </div>
    </form>
  )
}

export function TextField(props: { label: string; hint?: ReactNode; value: string; onChange: (v: string) => void; placeholder?: string; required?: boolean; disabled?: boolean }) {
  const { label, hint, onChange, ...rest } = props
  return (
    <Field label={label} hint={hint}>
      {(id) => <Input id={id} {...rest} onChange={(e) => onChange(e.target.value)} />}
    </Field>
  )
}

export function NumberField(props: { label: string; hint?: ReactNode; unit?: string; value: number | null; onChange: (v: number) => void; placeholder?: string }) {
  return (
    <Field label={props.label} hint={props.hint}>
      {(id) => (
        <div className="relative">
          <Input
            id={id}
            type="number"
            min={0}
            required={props.placeholder === undefined}
            placeholder={props.placeholder}
            value={props.value ?? ""}
            onChange={(e) => props.onChange(e.target.valueAsNumber)}
            className={props.unit ? "pr-24 [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none" : undefined}
          />
          {props.unit && <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-sm text-muted-foreground">{props.unit}</span>}
        </div>
      )}
    </Field>
  )
}

/** A secret that was saved is never shown, only replaced or removed. */
export function SecretField(props: { label: string; hint?: ReactNode; value: string; onChange: (v: string) => void; multiline?: boolean; optional?: boolean }) {
  const saved = props.value === MASK
  const common = {
    autoComplete: "off",
    placeholder: saved ? "Saved. Type to replace it" : "",
    value: saved ? "" : props.value,
  }
  return (
    <Field label={props.label} hint={props.hint}>
      {(id) => (
        <div className="flex gap-2">
          {props.multiline ? (
            <textarea
              id={id}
              {...common}
              rows={5}
              className="w-full rounded-md border border-input bg-card px-3 py-2 font-mono text-xs outline-none placeholder:font-sans placeholder:text-sm placeholder:text-muted-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50"
              onChange={(e) => props.onChange(e.target.value)}
            />
          ) : (
            <Input id={id} type="password" {...common} onChange={(e) => props.onChange(e.target.value)} />
          )}
          {saved && props.optional && (
            <Button type="button" variant="outline" onClick={() => props.onChange("")}>
              Remove
            </Button>
          )}
        </div>
      )}
    </Field>
  )
}

/** One entry per line. */
export function ListField(props: { label: string; hint?: ReactNode; value: string[]; onChange: (v: string[]) => void; placeholder?: string }) {
  return (
    <Field label={props.label} hint={props.hint}>
      {(id) => (
        <textarea
          id={id}
          rows={Math.max(2, props.value.length + 1)}
          placeholder={props.placeholder}
          value={props.value.join("\n")}
          className="w-full rounded-md border border-input bg-card px-3 py-2 font-mono text-[13px] outline-none placeholder:text-muted-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50"
          onChange={(e) => props.onChange(e.target.value.split("\n"))}
        />
      )}
    </Field>
  )
}
