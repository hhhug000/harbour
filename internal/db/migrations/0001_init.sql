CREATE TABLE users (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email        text,                        -- display only, never used to match accounts
  display_name text NOT NULL,
  is_admin     boolean NOT NULL DEFAULT false,
  disabled_at  timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE orgs (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  slug       text NOT NULL UNIQUE,
  name       text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE org_members (
  org_id  uuid NOT NULL REFERENCES orgs ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  role    text NOT NULL CHECK (role IN ('owner','member')),
  PRIMARY KEY (org_id, user_id)
);

CREATE TABLE oauth_identities (
  id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id           uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  provider          text NOT NULL,          -- key from HARBOUR_AUTH_PROVIDERS
  subject           text NOT NULL,          -- OIDC sub, or the OAuth2 provider's stable id
  email             text,
  email_verified    boolean NOT NULL DEFAULT false,
  access_token_enc  bytea,                  -- AES-256-GCM
  refresh_token_enc bytea,
  token_expires_at  timestamptz,
  last_login_at     timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  UNIQUE (provider, subject)
);
CREATE INDEX ON oauth_identities (user_id);

CREATE TABLE sessions (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id      uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  token_hash   bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
  user_agent   text,
  ip           inet,
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,
  revoked_at   timestamptz
);
CREATE INDEX ON sessions (user_id) WHERE revoked_at IS NULL;

CREATE TABLE git_connectors (
  id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id           uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  provider          text NOT NULL DEFAULT 'github' CHECK (provider = 'github'),
  external_user_id  bigint NOT NULL,
  external_login    text NOT NULL,
  access_token_enc  bytea,
  refresh_token_enc bytea,
  token_expires_at  timestamptz,
  linked_at         timestamptz NOT NULL DEFAULT now(),
  unlinked_at       timestamptz,            -- row survives so re-linking restores its apps
  UNIQUE (user_id, provider, external_user_id),
  CHECK (unlinked_at IS NULL OR (access_token_enc IS NULL AND refresh_token_enc IS NULL))
);
CREATE UNIQUE INDEX ON git_connectors (user_id, provider) WHERE unlinked_at IS NULL;

CREATE TABLE domain_acls (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  zone          text NOT NULL CHECK (zone = lower(zone)),  -- apps.example.com
  label_pattern text NOT NULL DEFAULT '*'
                CHECK (label_pattern ~ '^([a-z0-9]([a-z0-9-]*[a-z0-9])?|([a-z0-9][a-z0-9-]*)?\*)$'),
  user_id       uuid REFERENCES users ON DELETE CASCADE,
  org_id        uuid REFERENCES orgs ON DELETE CASCADE,
  created_by    uuid REFERENCES users ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(user_id, org_id) = 1),
  UNIQUE NULLS NOT DISTINCT (zone, label_pattern, user_id, org_id)
);

CREATE TABLE reserved_names (
  label  text PRIMARY KEY CHECK (label = lower(label)),
  reason text
);
INSERT INTO reserved_names (label, reason) VALUES
  ('harbour','dashboard'), ('registry','image registry'), ('www','infrastructure'),
  ('api','infrastructure'), ('admin','infrastructure'), ('auth','phishing'),
  ('login','phishing'), ('mail','infrastructure'), ('npm','infrastructure'),
  ('portainer','infrastructure');

CREATE TABLE nodes (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name           text NOT NULL UNIQUE,      -- server-1
  token_hash     bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
  advertise_addr inet,                      -- private IP the router dials
  is_builder     boolean NOT NULL DEFAULT false,
  agent_version  text,
  last_seen_at   timestamptz,
  disabled_at    timestamptz,
  created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE apps (
  id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  owner_user_id          uuid REFERENCES users ON DELETE RESTRICT,
  owner_org_id           uuid REFERENCES orgs ON DELETE RESTRICT,
  name                   text NOT NULL,
  subdomain              text NOT NULL CHECK (subdomain ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
  zone                   text NOT NULL CHECK (zone = lower(zone)),
  hostname               text GENERATED ALWAYS AS (subdomain || '.' || zone) STORED UNIQUE,
  source_type            text NOT NULL CHECK (source_type IN ('github','git','zip')),
  git_connector_id       uuid REFERENCES git_connectors ON DELETE SET NULL,
  github_installation_id bigint,
  github_repo_id         bigint,            -- survives repo renames
  git_url                text,
  git_token_enc          bytea,
  git_branch             text,
  auto_deploy            boolean NOT NULL DEFAULT true,
  dockerfile_path        text NOT NULL DEFAULT 'Dockerfile',
  container_port         integer NOT NULL DEFAULT 80 CHECK (container_port BETWEEN 1 AND 65535),
  env_enc                bytea,             -- encrypted JSON object
  memory_mb              integer NOT NULL DEFAULT 512 CHECK (memory_mb >= 16),
  cpu_millis             integer NOT NULL DEFAULT 1000 CHECK (cpu_millis > 0),
  strategy               text NOT NULL DEFAULT 'sequential' CHECK (strategy IN ('sequential','canary')),
  canary_soak_seconds    integer NOT NULL DEFAULT 300 CHECK (canary_soak_seconds >= 0),
  failure_policy         text NOT NULL DEFAULT 'rollback' CHECK (failure_policy IN ('abort','rollback')),
  healthcheck_path       text NOT NULL DEFAULT '/' CHECK (healthcheck_path LIKE '/%'),
  healthcheck_timeout_s  integer NOT NULL DEFAULT 60 CHECK (healthcheck_timeout_s > 0),
  created_at             timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(owner_user_id, owner_org_id) = 1),
  CHECK (source_type <> 'github' OR github_repo_id IS NOT NULL),
  CHECK (source_type <> 'git' OR git_url IS NOT NULL)
);
CREATE INDEX ON apps (github_repo_id) WHERE source_type = 'github';

CREATE TABLE app_nodes (                    -- the ordered server list
  app_id   uuid NOT NULL REFERENCES apps ON DELETE CASCADE,
  node_id  uuid NOT NULL REFERENCES nodes ON DELETE RESTRICT,
  position integer NOT NULL CHECK (position >= 0),
  PRIMARY KEY (app_id, node_id),
  UNIQUE (app_id, position) DEFERRABLE INITIALLY DEFERRED
);

CREATE TABLE deployments (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  app_id         uuid NOT NULL REFERENCES apps ON DELETE CASCADE,
  number         integer NOT NULL,
  kind           text NOT NULL DEFAULT 'deploy' CHECK (kind IN ('deploy','redeploy','teardown')),
  trigger        text NOT NULL CHECK (trigger IN ('manual','webhook','upload')),
  triggered_by   uuid REFERENCES users ON DELETE SET NULL,
  commit_sha     text,
  commit_message text,
  source_archive text,                      -- path below /data/sources
  image_ref      text,
  image_digest   text CHECK (image_digest ~ '^sha256:[0-9a-f]{64}$'),
  config         jsonb NOT NULL,            -- frozen strategy, node order, limits; no secrets
  status         text NOT NULL DEFAULT 'queued' CHECK (status IN
                 ('queued','fetching','building','rolling_out','rolling_back',
                  'succeeded','failed','rolled_back','cancelled','superseded')),
  error          text,
  created_at     timestamptz NOT NULL DEFAULT now(),
  started_at     timestamptz,
  finished_at    timestamptz,
  UNIQUE (app_id, number)
);

CREATE TABLE deployment_steps (             -- also the work list agents poll
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  deployment_id uuid NOT NULL REFERENCES deployments ON DELETE CASCADE,
  position      integer NOT NULL,
  kind          text NOT NULL CHECK (kind IN
                ('fetch','build','start','promote','soak','retire','restore')),
  node_id       uuid REFERENCES nodes ON DELETE RESTRICT,  -- NULL: runs in harbour-control
  state         text NOT NULL DEFAULT 'pending' CHECK (state IN
                ('pending','ready','running','succeeded','failed','skipped')),
  attempt       integer NOT NULL DEFAULT 0,
  max_attempts  integer NOT NULL DEFAULT 3,
  lease_until   timestamptz,
  result        jsonb,
  error         text,
  started_at    timestamptz,
  finished_at   timestamptz,
  UNIQUE (deployment_id, position)
);
CREATE INDEX ON deployment_steps (node_id) WHERE state IN ('ready','running');

CREATE TABLE app_instances (                -- source of truth for routing
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  app_id        uuid NOT NULL REFERENCES apps ON DELETE CASCADE,
  node_id       uuid NOT NULL REFERENCES nodes ON DELETE RESTRICT,
  deployment_id uuid NOT NULL REFERENCES deployments ON DELETE CASCADE,
  container_id  text,
  host_port     integer CHECK (host_port BETWEEN 1 AND 65535),
  state         text NOT NULL CHECK (state IN ('starting','healthy','live','retired','failed')),
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX one_live_per_node ON app_instances (app_id, node_id) WHERE state = 'live';

CREATE TABLE deployment_logs (
  id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,  -- SSE Last-Event-ID
  deployment_id uuid NOT NULL REFERENCES deployments ON DELETE CASCADE,
  step_id       uuid REFERENCES deployment_steps ON DELETE CASCADE,
  stream        text NOT NULL CHECK (stream IN ('stdout','stderr','system')),
  line          text NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON deployment_logs (deployment_id, id);

CREATE TABLE jobs (
  id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  app_id        uuid NOT NULL REFERENCES apps ON DELETE CASCADE,
  deployment_id uuid NOT NULL REFERENCES deployments ON DELETE CASCADE,
  state         text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','done','failed')),
  attempt       integer NOT NULL DEFAULT 0,
  max_attempts  integer NOT NULL DEFAULT 5,
  run_at        timestamptz NOT NULL DEFAULT now(),
  lease_until   timestamptz,
  last_error    text
);
CREATE UNIQUE INDEX one_running_job_per_app ON jobs (app_id) WHERE state = 'running';
CREATE INDEX ON jobs (run_at, id) WHERE state = 'queued';

CREATE TABLE webhook_deliveries (           -- replay protection
  delivery_id text PRIMARY KEY,             -- X-GitHub-Delivery
  received_at timestamptz NOT NULL DEFAULT now()
);
