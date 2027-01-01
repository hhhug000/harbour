import { useEffect } from "react"
import { Link, useSearchParams } from "react-router"

import { Empty, ErrorText, useAction } from "@/components/common"
import { Button } from "@/components/ui/button"
import { Card, CardBody, CardHeader } from "@/components/ui/card"
import { api, type User } from "@/lib/api"

const key = "command-request"

/** Remembers the request while the browser is away at the login provider. */
export const keepCommandRequest = (search: string) => sessionStorage.setItem(key, JSON.stringify({ search, at: Date.now() }))

export function savedCommandRequest(): string | null {
  try {
    const saved = JSON.parse(sessionStorage.getItem(key) ?? "null") as { search: string; at: number } | null
    return saved && Date.now() - saved.at < 10 * 60_000 ? saved.search : null
  } catch {
    return null
  }
}

/** Where `harbour login` sends people. */
export function ApproveCommand({ me }: { me: User }) {
  const [params] = useSearchParams()
  const request = params.get("request") ?? ""
  const name = params.get("name") ?? ""
  useEffect(() => sessionStorage.removeItem(key), [])
  const approve = useAction(() => api("POST", "/cli/approve", { request, name }))
  if (!/^[0-9a-f]{64}$/.test(request)) return <Empty title="This link is not complete">Run harbour login again and open the whole address it shows.</Empty>
  return (
    <Card className="mx-auto mt-6 w-full max-w-lg">
      {approve.isSuccess ? (
        <>
          <CardHeader title="You are signed in" description="Go back to your terminal. You can close this page." />
          <CardBody>
            <Button asChild variant="outline" className="self-start">
              <Link to="/">See your projects</Link>
            </Button>
          </CardBody>
        </>
      ) : (
        <>
          <CardHeader title="Sign in to the harbour command?" description={name ? `On a computer that calls itself ${name}.` : undefined} />
          <CardBody>
            <p className="rounded-lg bg-tint py-6 text-center font-mono text-3xl font-semibold tracking-widest">
              {request.slice(0, 4).toUpperCase()}-{request.slice(4, 8).toUpperCase()}
            </p>
            <p className="text-sm text-muted-foreground">
              Approve this only if you just ran <code className="font-mono text-foreground">harbour login</code> and your terminal shows the same code. It can then
              deploy projects as {me.name}. You can sign it out under Account.
            </p>
            <div className="flex flex-wrap gap-2">
              <Button disabled={approve.isPending} onClick={() => approve.mutate(undefined)}>
                Approve
              </Button>
              <Button asChild variant="outline">
                <Link to="/">Cancel</Link>
              </Button>
            </div>
            <ErrorText error={approve.error} />
          </CardBody>
        </>
      )}
    </Card>
  )
}
