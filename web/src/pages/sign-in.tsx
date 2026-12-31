import { useQuery } from "@tanstack/react-query"
import type { ReactNode } from "react"

import { ErrorText } from "@/components/common"
import { Button } from "@/components/ui/button"
import { Card, CardDescription, CardTitle } from "@/components/ui/card"
import { api } from "@/lib/api"

export interface Provider {
  key: string
  name: string
}

export function SignIn({ children }: { children?: ReactNode }) {
  const providers = useQuery({ queryKey: ["providers"], queryFn: () => api<Provider[]>("GET", "/auth/providers") })
  return (
    <main className="mx-auto flex min-h-svh max-w-sm flex-col justify-center gap-6 p-6">
      <Card>
        <CardTitle>Sign in to Harbour</CardTitle>
        {children}
        <ErrorText error={providers.error} />
        {providers.data?.map((p) => (
          <Button key={p.key} asChild>
            <a href={`/auth/login/${p.key}`}>Continue with {p.name}</a>
          </Button>
        ))}
        {providers.data?.length === 0 && (
          <CardDescription>No login provider is set up. Set HARBOUR_AUTH_PROVIDERS and restart Harbour.</CardDescription>
        )}
      </Card>
    </main>
  )
}
