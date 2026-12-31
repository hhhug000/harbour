import { useQuery } from "@tanstack/react-query"
import { Anchor } from "lucide-react"
import type { ReactNode } from "react"

import { ErrorText } from "@/components/common"
import { Button } from "@/components/ui/button"
import { api } from "@/lib/api"

export interface Provider {
  key: string
  name: string
}

export function SignIn({ children }: { children?: ReactNode }) {
  const providers = useQuery({ queryKey: ["providers"], queryFn: () => api<Provider[]>("GET", "/auth/providers") })
  return (
    <main className="mx-auto flex min-h-svh max-w-xs flex-col justify-center gap-6 p-4 text-center">
      <span className="mx-auto grid size-12 place-items-center rounded-xl bg-primary text-primary-foreground">
        <Anchor className="size-6" aria-hidden />
      </span>
      <h1 className="text-2xl font-semibold tracking-tight">Sign in to Harbour</h1>
      {children}
      <ErrorText error={providers.error} />
      <div className="flex flex-col gap-3 empty:hidden">
        {providers.data?.map((p, i) => (
          <Button key={p.key} asChild variant={i === 0 ? "default" : "outline"} className="h-10">
            <a href={`/auth/login/${p.key}`}>Continue with {p.name}</a>
          </Button>
        ))}
      </div>
      {providers.data?.length === 0 && (
        <p className="text-sm text-muted-foreground">No login provider is set up. Add one to the control plane stack with HARBOUR_AUTH_PROVIDERS, then update the stack.</p>
      )}
    </main>
  )
}
