import { useQuery } from "@tanstack/react-query"
import { Plus } from "lucide-react"

import { ErrorText, Field, PageTitle } from "@/components/common"
import { ListField, type LoginProvider, NumberField, SecretField, SectionForm, TextField, useSettings } from "@/components/section-form"
import { Button } from "@/components/ui/button"
import { Card, CardBody, CardFooter, CardHeader } from "@/components/ui/card"
import { Input, Select } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { api } from "@/lib/api"

const two = "grid sm:grid-cols-2"

export function General() {
  return (
    <SectionForm section="general" title="General" description="Addresses and routing. Changes apply at once.">
      {(v, set) => (
        <>
          <Card>
            <CardHeader title="Addresses" />
            <CardBody className={two}>
              <TextField
                label="Dashboard address"
                required
                value={v.publicUrl}
                onChange={(publicUrl) => set({ publicUrl })}
                hint="Add the new callback URL to your login provider first. The address from the stack keeps working."
              />
              <TextField
                label="Apps domain"
                required
                value={v.appsDomain}
                onChange={(appsDomain) => set({ appsDomain })}
                hint="Projects live at name.domain. Changing it moves every project; your wildcard DNS and proxy host must cover it."
              />
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Fixed routes" description="Host names the router sends to a fixed address instead of a project, such as an internal tool." />
            <CardBody>
              {v.routes.map((r, i) => {
                const change = (part: Partial<typeof r>) => set({ routes: v.routes.map((x, j) => (j === i ? { ...x, ...part } : x)) })
                return (
                  <div key={i} className="grid gap-2 sm:grid-cols-[1fr_1fr_auto]">
                    <Input aria-label="Host name" required placeholder="grafana.apps.example.com" value={r.host} onChange={(e) => change({ host: e.target.value })} />
                    <Input aria-label="Target" required placeholder="http://10.0.0.12:3000" value={r.target} onChange={(e) => change({ target: e.target.value })} />
                    <Button type="button" variant="outline" onClick={() => set({ routes: v.routes.filter((_, j) => j !== i) })}>
                      Remove
                    </Button>
                  </div>
                )
              })}
              <Button type="button" variant="outline" size="sm" className="self-start" onClick={() => set({ routes: [...v.routes, { host: "", target: "" }] })}>
                <Plus aria-hidden /> Add route
              </Button>
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Project pictures" />
            <CardBody>
              <Switch
                label="Take screenshots of projects"
                hint="After each deployment and once a day, a server opens the project's front page in a throwaway browser. The browser is downloaded to each server once, about 240 MB."
                checked={v.screenshots}
                onCheckedChange={(screenshots) => set({ screenshots })}
              />
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Trusted proxies" />
            <CardBody>
              <ListField
                label="Proxy addresses"
                value={v.trustedProxies}
                onChange={(trustedProxies) => set({ trustedProxies })}
                placeholder="10.0.0.5/32"
                hint="Nginx Proxy Manager's address as the router sees it, one per line. Only these may say who the visitor is. Leave empty to use NPM_CIDR from the router's stack."
              />
            </CardBody>
          </Card>
        </>
      )}
    </SectionForm>
  )
}

const blank: LoginProvider = {
  key: "",
  name: "",
  type: "oidc",
  clientId: "",
  clientSecret: "",
  scopes: [],
  issuer: "",
  authUrl: "",
  tokenUrl: "",
  userinfoUrl: "",
  subjectField: "",
  nameField: "",
  emailField: "",
}

export function SignInSettings() {
  const settings = useSettings()
  const known = settings.data?.login.providers.length ?? 0
  return (
    <SectionForm section="login" title="Sign-in" description="Who can sign in to Harbour, and how.">
      {(v, set) => (
        <>
          <Card>
            <CardHeader title="Accounts" />
            <CardBody>
              <Switch
                label="Open sign-up"
                hint="Anyone your providers accept gets an account, without any permissions. When off, only existing accounts can sign in."
                checked={v.openSignup}
                onCheckedChange={(openSignup) => set({ openSignup })}
              />
              <div className="grid gap-5 sm:grid-cols-2">
                <NumberField label="Stay signed in for" unit="days" value={v.sessionDays} onChange={(sessionDays) => set({ sessionDays })} hint="Applies to new sign-ins." />
                <NumberField label="Sign out after inactivity" unit="days" value={v.idleDays} onChange={(idleDays) => set({ idleDays })} />
                <NumberField
                  label="Keep the harbour command signed in for"
                  unit="days"
                  value={v.cliDays}
                  onChange={(cliDays) => set({ cliDays })}
                  hint="Counted from the last time it was used."
                />
              </div>
            </CardBody>
          </Card>
          {v.providers.map((p, i) => {
            const change = (part: Partial<LoginProvider>) => set({ providers: v.providers.map((x, j) => (j === i ? { ...x, ...part } : x)) })
            return (
              <Card key={i}>
                <CardHeader title={p.name || "New login provider"} />
                <CardBody className={two}>
                  <TextField label="Button text" placeholder="My company" value={p.name} onChange={(name) => change({ name })} hint={`Shown as “Continue with ${p.name || "…"}”.`} />
                  <TextField
                    label="ID"
                    required
                    disabled={i < known}
                    placeholder="my-idp"
                    value={p.key}
                    onChange={(key) => change({ key: key.toLowerCase() })}
                    hint={
                      <>
                        Redirect URL to register: <code className="break-all select-all">{`${settings.data?.general.publicUrl}/auth/callback/${p.key || "…"}`}</code>
                      </>
                    }
                  />
                  <Field label="Type">
                    {(id) => (
                      <Select id={id} value={p.type} onChange={(e) => change({ type: e.target.value })}>
                        <option value="oidc">OpenID Connect</option>
                        <option value="oauth2">OAuth 2.0 (such as GitHub)</option>
                      </Select>
                    )}
                  </Field>
                  {p.type === "oidc" ? (
                    <TextField label="Issuer URL" required placeholder="https://id.example.com" value={p.issuer} onChange={(issuer) => change({ issuer })} />
                  ) : (
                    <>
                      <TextField label="Authorization URL" required value={p.authUrl} onChange={(authUrl) => change({ authUrl })} />
                      <TextField label="Token URL" required value={p.tokenUrl} onChange={(tokenUrl) => change({ tokenUrl })} />
                      <TextField label="User info URL" required value={p.userinfoUrl} onChange={(userinfoUrl) => change({ userinfoUrl })} />
                      <TextField label="User ID field" required placeholder="id" value={p.subjectField} onChange={(subjectField) => change({ subjectField })} hint="A field that never changes for a person." />
                      <TextField label="Name field" placeholder="name" value={p.nameField} onChange={(nameField) => change({ nameField })} />
                      <TextField label="Email field" placeholder="email" value={p.emailField} onChange={(emailField) => change({ emailField })} />
                    </>
                  )}
                  <TextField label="Client ID" required value={p.clientId} onChange={(clientId) => change({ clientId })} />
                  <SecretField label="Client secret" value={p.clientSecret} onChange={(clientSecret) => change({ clientSecret })} />
                  <TextField
                    label="Scopes"
                    placeholder={p.type === "oidc" ? "openid profile email" : ""}
                    value={p.scopes.join(" ")}
                    onChange={(s) => change({ scopes: s ? s.split(" ") : [] })}
                    hint="Separated by spaces."
                  />
                </CardBody>
                <CardFooter>
                  <span>People who only use this provider can no longer sign in once it is removed.</span>
                  <Button type="button" variant="outline" size="sm" onClick={() => set({ providers: v.providers.filter((_, j) => j !== i) })}>
                    Remove provider
                  </Button>
                </CardFooter>
              </Card>
            )
          })}
          <Button type="button" variant="outline" className="self-start" onClick={() => set({ providers: [...v.providers, blank] })}>
            <Plus aria-hidden /> Add login provider
          </Button>
        </>
      )}
    </SectionForm>
  )
}

export function Rollouts() {
  return (
    <SectionForm section="rollout" title="Rollouts" description="How new versions reach the servers. Applies to every project without an override.">
      {(v, set) => (
        <Card>
          <CardBody className={two}>
            <Field label="Strategy">
              {(id) => (
                <Select id={id} value={v.strategy} onChange={(e) => set({ strategy: e.target.value })}>
                  <option value="sequential">One copy after another</option>
                  <option value="canary">Canary: watch the first copy, then update the rest</option>
                </Select>
              )}
            </Field>
            <Field label="If a copy fails">
              {(id) => (
                <Select id={id} value={v.failurePolicy} onChange={(e) => set({ failurePolicy: e.target.value })}>
                  <option value="rollback">Roll every copy back</option>
                  <option value="abort">Stop and leave finished copies updated</option>
                </Select>
              )}
            </Field>
            <NumberField label="Watch the canary for" unit="seconds" value={v.soakSeconds} onChange={(soakSeconds) => set({ soakSeconds })} hint="Only used by the canary strategy." />
            <NumberField label="Let old versions finish for" unit="seconds" value={v.drainSeconds} onChange={(drainSeconds) => set({ drainSeconds })} hint="Open requests get this long before the old container stops." />
            <NumberField label="Wait for an offline server" unit="seconds" value={v.offlineSeconds} onChange={(offlineSeconds) => set({ offlineSeconds })} hint="After this, a rollout there fails and its projects are started on another server." />
          </CardBody>
        </Card>
      )}
    </SectionForm>
  )
}

function CleanupProblem() {
  const { data } = useQuery({ queryKey: ["registry"], queryFn: () => api<{ problem: string }>("GET", "/registry") })
  return data?.problem ? <ErrorText error={new Error(`Old versions could not be deleted: ${data.problem}`)} /> : null
}

export function Builds() {
  return (
    <SectionForm section="builds" title="Builds and registry" description="Where images are kept, and what a build may use.">
      {(v, set) => (
        <>
          <Card>
            <CardHeader title="Image registry" description="Built images are pushed here and pulled by every server." />
            <CardBody className={two}>
              <TextField
                label="Registry"
                placeholder="ghcr.io/you"
                value={v.registry}
                onChange={(registry) => set({ registry })}
                hint="Versions already built stay in the old registry when you change this, and no longer get a password."
              />
              <TextField label="User name" value={v.registryUsername} onChange={(registryUsername) => set({ registryUsername })} />
              <SecretField label="Password or token" optional value={v.registryPassword} onChange={(registryPassword) => set({ registryPassword })} />
              <TextField
                label="Internal address"
                placeholder={v.registry ? `https://${v.registry.split("/")[0]}` : "https://registry.example.com"}
                value={v.registryUrl}
                onChange={(registryUrl) => set({ registryUrl })}
                hint="Where Harbour itself reaches the registry. With the registry stack: http://harbour-registry:5000. Enter the password again when you change it."
              />
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Old versions" description="Images that no project needs are deleted from the registry. Running versions are always kept." />
            <CardBody className={two}>
              <NumberField
                label="Versions to keep"
                unit="per project"
                value={v.keepVersions}
                onChange={(keepVersions) => set({ keepVersions })}
                hint="The last successful versions, so that you can go back to one."
              />
              <CleanupProblem />
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Limits per build" />
            <CardBody className={two}>
              <NumberField label="Memory" unit="MB" value={v.memoryMb} onChange={(memoryMb) => set({ memoryMb })} />
              <NumberField label="CPU" unit="millicores" value={v.cpuMillis} onChange={(cpuMillis) => set({ cpuMillis })} hint="1000 is one core." />
              <NumberField label="Processes" value={v.pids} onChange={(pids) => set({ pids })} />
              <NumberField label="Time" unit="minutes" value={v.timeoutMinutes} onChange={(timeoutMinutes) => set({ timeoutMinutes })} />
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Sources" />
            <CardBody className={two}>
              <NumberField label="ZIP upload" unit="MB" value={v.maxUploadMb} onChange={(maxUploadMb) => set({ maxUploadMb })} hint="Your proxy may have a lower limit of its own." />
              <NumberField label="Unpacked source" unit="MB" value={v.maxSourceMb} onChange={(maxSourceMb) => set({ maxSourceMb })} />
              <NumberField label="Files in a source" value={v.maxSourceFiles} onChange={(maxSourceFiles) => set({ maxSourceFiles })} />
              <ListField
                label="Private git servers"
                value={v.allowPrivate}
                onChange={(allowPrivate) => set({ allowPrivate })}
                placeholder="10.0.0.20/32"
                hint="Repositories on your own network are refused unless their address is listed here, one per line."
              />
            </CardBody>
          </Card>
        </>
      )}
    </SectionForm>
  )
}

export function Limits() {
  return (
    <SectionForm section="limits" title="Limits" description="What one copy of a project may use at first; Scaling sets how far that may grow. Applies from each project's next deployment, unless it has an override.">
      {(v, set) => (
        <Card>
          <CardBody className={two}>
            <NumberField label="Memory" unit="MB" value={v.memoryMb} onChange={(memoryMb) => set({ memoryMb })} />
            <NumberField label="CPU" unit="millicores" value={v.cpuMillis} onChange={(cpuMillis) => set({ cpuMillis })} hint="1000 is one core." />
            <NumberField label="Processes" value={v.pids} onChange={(pids) => set({ pids })} />
            <NumberField label="Must be healthy within" unit="seconds" value={v.healthTimeout} onChange={(healthTimeout) => set({ healthTimeout })} />
            <NumberField label="Log kept on each server" unit="MB" value={v.logMb} onChange={(logMb) => set({ logMb })} hint="The oldest lines are dropped first." />
          </CardBody>
        </Card>
      )}
    </SectionForm>
  )
}

export function ScalingSettings() {
  return (
    <SectionForm section="scaling" title="Scaling" description="Projects start small and grow while they are busy. Changes apply at once.">
      {(v, set) => (
        <>
          <Card>
            <CardHeader title="Automatic scaling" />
            <CardBody>
              <Switch
                label="Follow the load"
                hint="A project short of CPU gets another copy, on another server if one has room. At the most copies, its CPU limit is raised. A project short of memory gets a higher limit first. When it is quiet, this is undone step by step."
                checked={v.enabled}
                onCheckedChange={(enabled) => set({ enabled })}
              />
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Size" description="Projects that may not run on multiple servers always have one copy; only their limits grow." />
            <CardBody className={two}>
              <NumberField label="Fewest copies" value={v.minCopies} onChange={(minCopies) => set({ minCopies })} hint="With 2, a project keeps answering when a server fails." />
              <NumberField
                label="Most copies"
                placeholder="One per server"
                value={v.maxCopies || null}
                onChange={(n) => set({ maxCopies: n || 0 })}
                hint="Leave empty to grow with the number of servers. A higher number lets copies share a server."
              />
              <NumberField label="Highest memory limit" unit="MB" value={v.maxMemoryMb} onChange={(maxMemoryMb) => set({ maxMemoryMb })} hint="Per copy." />
              <NumberField label="Highest CPU limit" unit="millicores" value={v.maxCpuMillis} onChange={(maxCpuMillis) => set({ maxCpuMillis })} hint="Per copy. 1000 is one core." />
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="When" description="Compared with the current limits, on average over all copies." />
            <CardBody className={two}>
              <NumberField label="Grow when CPU reaches" unit="%" value={v.cpuPercent} onChange={(cpuPercent) => set({ cpuPercent })} />
              <NumberField label="Grow when memory reaches" unit="%" value={v.memoryPercent} onChange={(memoryPercent) => set({ memoryPercent })} />
              <NumberField label="For at least" unit="seconds" value={v.upSeconds} onChange={(upSeconds) => set({ upSeconds })} hint="Short peaks are ignored." />
              <NumberField label="Shrink after being quiet for" unit="seconds" value={v.downSeconds} onChange={(downSeconds) => set({ downSeconds })} hint="Before each step down." />
            </CardBody>
          </Card>
        </>
      )}
    </SectionForm>
  )
}

export function GitHubApp() {
  const settings = useSettings()
  const url = settings.data?.general.publicUrl
  return (
    <SectionForm section="github" title="GitHub" description="A GitHub App lets people deploy their own repositories, and deploys when they push.">
      {(v, set) => (
        <>
          <Card>
            <CardHeader title="1. Create a GitHub App" description="In GitHub: Settings, Developer settings, GitHub Apps. Use these values." />
            <dl className="grid gap-x-6 gap-y-3 px-6 py-5 text-sm sm:grid-cols-[12rem_1fr]">
              {[
                ["Callback URL", `${url}/auth/github/callback`],
                ["Webhook URL", `${url}/webhooks/github`],
                ["Repository permissions", "Contents: read-only"],
                ["Events", "Push"],
              ].map(([k, value]) => (
                <div key={k} className="contents">
                  <dt className="text-muted-foreground">{k}</dt>
                  <dd className="font-mono text-[13px] break-all select-all">{value}</dd>
                </div>
              ))}
            </dl>
          </Card>
          <Card>
            <CardHeader title="2. Enter its details" description="Clear every field to turn GitHub off." />
            <CardBody className={two}>
              <TextField label="App ID" value={v.appId} onChange={(appId) => set({ appId })} />
              <TextField label="App name in its URL" placeholder="my-harbour" value={v.slug} onChange={(slug) => set({ slug })} hint="The last part of github.com/apps/…" />
              <TextField label="Client ID" value={v.clientId} onChange={(clientId) => set({ clientId })} />
              <SecretField label="Client secret" optional value={v.clientSecret} onChange={(clientSecret) => set({ clientSecret })} />
              <SecretField label="Webhook secret" optional value={v.webhookSecret} onChange={(webhookSecret) => set({ webhookSecret })} />
              <SecretField label="Private key" optional multiline value={v.privateKey} onChange={(privateKey) => set({ privateKey })} hint="The contents of the .pem file." />
            </CardBody>
          </Card>
        </>
      )}
    </SectionForm>
  )
}

const stack: [string, string, string][] = [
  ["HARBOUR_MASTER_KEY", "Control plane", "Encrypts everything else, including these settings. Back it up."],
  ["POSTGRES_PASSWORD", "Control plane", "Needed to open the database the settings are in."],
  ["HARBOUR_DASHBOARD_HOST", "Control plane, router, agents", "The first dashboard address, and the way back in if the one under General is wrong."],
  ["HARBOUR_BOOTSTRAP_ADMIN", "Control plane", "Makes the first administrator. Manage others under People."],
  ["HARBOUR_ROUTER_TOKEN", "Control plane, router", "How the router proves who it is."],
  ["HARBOUR_NODE_TOKEN", "Agent", "How a server proves who it is. Replace it under Servers."],
  ["NODE_PRIVATE_IP", "Agent", "The address a server's apps listen on."],
  ["ROUTER_BIND_ADDR, ROUTER_PORT", "Router", "Where Nginx Proxy Manager reaches Harbour."],
  ["NPM_CIDR", "Router", "Proxies to trust until some are entered under General."],
  ["REGISTRY_HOST", "Router", "The host name of your own registry."],
  ["REGISTRY_USERNAME, REGISTRY_PASSWORD", "Registry", "The login your registry checks. Enter the same under Builds and registry."],
  ["HARBOUR_VERSION", "All", "The version of Harbour to run."],
]

export function StackSettings() {
  return (
    <div className="flex max-w-4xl flex-col gap-6">
      <PageTitle description="A few values are needed before Harbour can read its settings, or by containers on other servers. Change them in Portainer and update the stack.">
        Set in the stack
      </PageTitle>
      <Card>
        <ul className="divide-y">
          {stack.map(([name, where, why]) => (
            <li key={name} className="grid gap-x-6 gap-y-1 px-6 py-4 text-sm sm:grid-cols-[17rem_1fr]">
              <code className="text-[13px] font-medium break-words">{name}</code>
              <span>
                {why} <span className="block text-muted-foreground">{where}</span>
              </span>
            </li>
          ))}
        </ul>
      </Card>
    </div>
  )
}
