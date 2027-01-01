-- Old images are deleted from the registry. The deployment stays as history,
-- but can no longer be run again.
ALTER TABLE deployments ADD COLUMN image_removed_at timestamptz;

-- What deleted projects leave in the registry, until it is deleted there too.
CREATE TABLE removed_repositories (
  repository text PRIMARY KEY,              -- registry.example.com/harbour/<app id>
  removed_at timestamptz NOT NULL DEFAULT now()
);
