import { useQuery } from "@tanstack/react-query"
import type { ReactNode } from "react"

import { Mark, Scene } from "@/components/art"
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
    <main className="grid min-h-svh max-lg:content-start lg:grid-cols-[1.1fr_1fr]">
      <Scene wide className="h-48 w-full lg:hidden" />
      <Scene className="order-last h-full w-full max-lg:hidden" />
      <div className="mx-auto flex w-full max-w-sm flex-col justify-center gap-6 p-6 max-lg:justify-start max-lg:pt-12">
        <Mark className="size-12" />
        <div className="space-y-2">
          <h1 className="text-3xl font-semibold tracking-tight">Sign in to Harbour</h1>
          <p className="text-muted-foreground">Bring your code in. Harbour builds it, runs it and gives it an address.</p>
        </div>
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
      </div>
    </main>
  )
}
