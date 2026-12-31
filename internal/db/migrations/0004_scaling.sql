-- An app runs as one or more copies. A copy keeps its slot for as long as it
-- lives; several copies may share a server.
ALTER TABLE app_instances
  ADD COLUMN slot       integer NOT NULL DEFAULT 0,
  ADD COLUMN memory_mb  integer NOT NULL DEFAULT 0,
  ADD COLUMN cpu_millis integer NOT NULL DEFAULT 0,
  ADD COLUMN retired_by uuid REFERENCES deployments ON DELETE SET NULL;  -- the rollout that replaced it
ALTER TABLE deployment_steps ADD COLUMN slot integer;

-- Until now there was one copy per server, so the server's number is a slot.
WITH numbered AS (SELECT id, row_number() OVER (ORDER BY id) - 1 AS n FROM nodes)
UPDATE app_instances i SET slot = numbered.n, memory_mb = (d.config->>'memoryMb')::integer, cpu_millis = (d.config->>'cpuMillis')::integer
FROM numbered, deployments d WHERE numbered.id = i.node_id AND d.id = i.deployment_id;
WITH numbered AS (SELECT id, row_number() OVER (ORDER BY id) - 1 AS n FROM nodes)
UPDATE deployment_steps s SET slot = numbered.n FROM numbered
WHERE numbered.id = s.node_id AND s.kind IN ('start','promote','soak');

DROP INDEX one_live_per_node;
CREATE UNIQUE INDEX one_live_per_slot ON app_instances (app_id, slot) WHERE state = 'live';

-- What scaling did is kept as deployments of kind 'scale'. They have no number
-- of their own; version_id is the deployment whose image they run.
ALTER TABLE deployments
  ALTER COLUMN number DROP NOT NULL,
  ADD COLUMN version_id uuid REFERENCES deployments ON DELETE CASCADE,
  ADD COLUMN env_enc bytea,                 -- the variables every copy of this version gets
  DROP CONSTRAINT deployments_kind_check,
  DROP CONSTRAINT deployments_trigger_check,
  ADD CONSTRAINT deployments_kind_check CHECK (kind IN ('deploy','redeploy','teardown','scale')),
  ADD CONSTRAINT deployments_trigger_check CHECK (trigger IN ('manual','webhook','upload','auto')),
  ADD CONSTRAINT deployments_version_check CHECK ((kind = 'scale') = (version_id IS NOT NULL) AND (kind = 'scale') = (number IS NULL));
UPDATE deployments d SET env_enc = a.env_enc FROM apps a
WHERE a.id = d.app_id AND (d.finished_at IS NULL OR EXISTS (SELECT 1 FROM app_instances WHERE deployment_id = d.id));

ALTER TABLE deployment_steps
  DROP CONSTRAINT deployment_steps_kind_check,
  ADD CONSTRAINT deployment_steps_kind_check CHECK (kind IN
    ('fetch','build','start','promote','soak','retire','restore','resize','release'));

ALTER TABLE apps
  ADD COLUMN min_copies        integer CHECK (min_copies BETWEEN 1 AND 100),   -- NULL follows the settings
  ADD COLUMN max_copies        integer CHECK (max_copies BETWEEN 1 AND 100),
  ADD COLUMN raised_memory_mb  integer,     -- limits raised by scaling
  ADD COLUMN raised_cpu_millis integer;

ALTER TABLE nodes
  ADD COLUMN cpus      integer,             -- reported by the agent
  ADD COLUMN memory_mb integer;
