-- Settings saved in the admin panel, one encrypted JSON document per section.
-- A section that is not here uses the values from the stack.
CREATE TABLE settings (
  section    text PRIMARY KEY,
  value_enc  bytea NOT NULL,
  updated_by uuid REFERENCES users ON DELETE SET NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE nodes
  ADD COLUMN position integer NOT NULL DEFAULT 0,           -- rollout order
  ADD COLUMN accepts_apps boolean NOT NULL DEFAULT true;
UPDATE nodes SET position = o.n FROM (SELECT id, row_number() OVER (ORDER BY name) AS n FROM nodes) o WHERE o.id = nodes.id;

-- Users only choose whether an app may run on several servers. From here on
-- app_nodes holds servers an administrator pinned an app to; without any,
-- Harbour chooses.
ALTER TABLE apps ADD COLUMN multi_server boolean NOT NULL DEFAULT true;
UPDATE apps SET multi_server = (SELECT count(*) > 1 FROM app_nodes WHERE app_id = apps.id);
DELETE FROM app_nodes a WHERE (SELECT count(*) FROM app_nodes WHERE app_id = a.app_id) = (SELECT count(*) FROM nodes);

-- These columns become an administrator's overrides: NULL follows the settings.
ALTER TABLE apps
  ALTER COLUMN strategy DROP NOT NULL, ALTER COLUMN strategy DROP DEFAULT,
  ALTER COLUMN canary_soak_seconds DROP NOT NULL, ALTER COLUMN canary_soak_seconds DROP DEFAULT,
  ALTER COLUMN failure_policy DROP NOT NULL, ALTER COLUMN failure_policy DROP DEFAULT,
  ALTER COLUMN memory_mb DROP NOT NULL, ALTER COLUMN memory_mb DROP DEFAULT,
  ALTER COLUMN cpu_millis DROP NOT NULL, ALTER COLUMN cpu_millis DROP DEFAULT,
  ALTER COLUMN healthcheck_timeout_s DROP NOT NULL, ALTER COLUMN healthcheck_timeout_s DROP DEFAULT;
UPDATE apps SET
  canary_soak_seconds   = CASE WHEN strategy = 'canary' THEN canary_soak_seconds END,
  strategy              = nullif(strategy, 'sequential'),
  failure_policy        = nullif(failure_policy, 'rollback'),
  memory_mb             = nullif(memory_mb, 512),
  cpu_millis            = nullif(cpu_millis, 1000),
  healthcheck_timeout_s = nullif(healthcheck_timeout_s, 60);
