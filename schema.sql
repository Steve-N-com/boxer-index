CREATE TABLE IF NOT EXISTS dogs (
 id bigserial PRIMARY KEY, name text NOT NULL, norm text NOT NULL,
 dob date, sex text NOT NULL DEFAULT '' CHECK (sex IN ('','M','F')),
 colour text NOT NULL DEFAULT '', sire_id bigint REFERENCES dogs, dam_id bigint REFERENCES dogs,
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK (sire_id IS NULL OR sire_id <> id), CHECK (dam_id IS NULL OR dam_id <> id),
 CHECK (sire_id IS NULL OR dam_id IS NULL OR sire_id <> dam_id)
);
CREATE INDEX IF NOT EXISTS dogs_norm ON dogs(norm);
CREATE INDEX IF NOT EXISTS dogs_sire ON dogs(sire_id);
CREATE INDEX IF NOT EXISTS dogs_dam ON dogs(dam_id);
CREATE TABLE IF NOT EXISTS registrations (
 registry text NOT NULL, number text NOT NULL, dog_id bigint NOT NULL REFERENCES dogs,
 PRIMARY KEY(registry,number)
);
CREATE TABLE IF NOT EXISTS observations (
 source text NOT NULL, source_id text NOT NULL, dog_id bigint NOT NULL REFERENCES dogs,
 payload jsonb NOT NULL, observed_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(source,source_id)
);
CREATE TABLE IF NOT EXISTS conflicts (
 id bigserial PRIMARY KEY, dog_id bigint REFERENCES dogs, source text NOT NULL,
 source_id text NOT NULL, reason text NOT NULL, payload jsonb NOT NULL,
 resolved boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(source,source_id,reason)
);
CREATE TABLE IF NOT EXISTS catalogue (
 source text NOT NULL, source_id text NOT NULL, norm text NOT NULL, regkey text NOT NULL,
 sire_key text NOT NULL, dam_key text NOT NULL, payload jsonb NOT NULL,
 PRIMARY KEY(source,source_id)
);
CREATE INDEX IF NOT EXISTS catalogue_norm ON catalogue(norm);
CREATE INDEX IF NOT EXISTS catalogue_reg ON catalogue(regkey);
CREATE INDEX IF NOT EXISTS catalogue_sire ON catalogue(sire_key);
CREATE INDEX IF NOT EXISTS catalogue_dam ON catalogue(dam_key);
CREATE TABLE IF NOT EXISTS roots (
 dog_id bigint PRIMARY KEY REFERENCES dogs, ancestors boolean NOT NULL DEFAULT true,
 ancestor_limit int NOT NULL DEFAULT 0 CHECK(ancestor_limit BETWEEN 0 AND 100),
 offspring boolean NOT NULL DEFAULT false, offspring_limit int NOT NULL DEFAULT 1 CHECK(offspring_limit BETWEEN 0 AND 100),
 offspring_ancestors boolean NOT NULL DEFAULT false, enabled boolean NOT NULL DEFAULT true,
 run bigint NOT NULL DEFAULT 0, refresh_hours int NOT NULL DEFAULT 168 CHECK(refresh_hours BETWEEN 1 AND 8760),
 next_run timestamptz NOT NULL DEFAULT now()
);
-- Existing roots retain their original refresh behaviour by default.
ALTER TABLE roots ADD COLUMN IF NOT EXISTS missing_ancestors_only boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS jobs (
 id bigserial PRIMARY KEY, root_id bigint NOT NULL REFERENCES roots(dog_id) ON DELETE CASCADE,
 run bigint NOT NULL, dog_id bigint NOT NULL REFERENCES dogs, direction text NOT NULL CHECK(direction IN ('self','up','down','up-offspring')),
 depth int NOT NULL CHECK(depth>=0), state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','done','failed','paused','cancelled')),
 attempts int NOT NULL DEFAULT 0, available_at timestamptz NOT NULL DEFAULT now(),
 lease_until timestamptz, error text NOT NULL DEFAULT '', updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(root_id,run,dog_id,direction)
);
CREATE INDEX IF NOT EXISTS jobs_ready ON jobs(state,available_at);

-- Allow user-controlled states on existing installations as well as new ones.
ALTER TABLE jobs DROP CONSTRAINT IF EXISTS jobs_state_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_state_check
 CHECK(state IN ('queued','running','done','failed','paused','cancelled'));

-- Preserve source locations independently of the latest observation payload.
ALTER TABLE catalogue ADD COLUMN IF NOT EXISTS filenames text[] NOT NULL DEFAULT '{}';
CREATE TABLE IF NOT EXISTS source_locations (
 dog_id bigint NOT NULL REFERENCES dogs,
 source text NOT NULL, source_id text NOT NULL,
 kind text NOT NULL CHECK(kind IN ('file','url','lookup')),
 relation text NOT NULL CHECK(relation IN ('record','sire','dam')),
 location text NOT NULL,
 PRIMARY KEY(dog_id,source,source_id,kind,relation,location)
);
-- Disputed parent reports are retained as source links on the child,
-- not as evidence supporting the currently accepted parent relationship.
ALTER TABLE source_locations DROP CONSTRAINT IF EXISTS source_locations_relation_check;
ALTER TABLE source_locations ADD CONSTRAINT source_locations_relation_check
 CHECK(relation IN ('record','sire','dam','disputed_sire','disputed_dam'));
CREATE INDEX IF NOT EXISTS source_locations_source_id ON source_locations(source,source_id);
-- Earlier versions already retained explicit URLs in observation payloads.
-- The API additionally validates URLs before returning them as clickable links.
INSERT INTO source_locations(dog_id,source,source_id,kind,relation,location)
 SELECT dog_id,source,source_id,'url','record',payload->>'url' FROM observations
 WHERE jsonb_typeof(payload->'url')='string' AND payload->>'url' ~* '^https?://' AND octet_length(payload->>'url')<=1000
 ON CONFLICT DO NOTHING;

-- A shared gate for the single authorised remote adapter. Persist both the
-- inter-request delay and backoff so restarting or scaling cannot reset them.
CREATE TABLE IF NOT EXISTS source_request_gate (
 id int PRIMARY KEY CHECK(id=1),
 next_request_at timestamptz NOT NULL DEFAULT now(),
 revision bigint NOT NULL DEFAULT 0,
 failures int NOT NULL DEFAULT 0 CHECK(failures BETWEEN 0 AND 6)
);
INSERT INTO source_request_gate(id) VALUES(1) ON CONFLICT DO NOTHING;

-- Separate persistent cooldowns for approved public registries.
ALTER TABLE source_request_gate DROP CONSTRAINT IF EXISTS source_request_gate_id_check;
INSERT INTO source_request_gate(id) VALUES(2),(3),(4),(5),(6),(7),(8),(9),(10),(11),(12),(13),(14),(15),(16),(17) ON CONFLICT DO NOTHING;

-- User-provided profile links are hints, not verified observations.
CREATE TABLE IF NOT EXISTS registry_seeds (
 dog_id bigint NOT NULL REFERENCES dogs,
 source text NOT NULL,
 source_id text NOT NULL,
 PRIMARY KEY(dog_id,source)
);

-- Decisions are audited, and an unchanged rejected report need not be reviewed
-- again on every scheduled refresh.
ALTER TABLE conflicts ADD COLUMN IF NOT EXISTS resolution text NOT NULL DEFAULT '';
ALTER TABLE conflicts ADD COLUMN IF NOT EXISTS resolved_at timestamptz;
ALTER TABLE conflicts DROP CONSTRAINT IF EXISTS conflicts_source_source_id_reason_key;
CREATE UNIQUE INDEX IF NOT EXISTS conflicts_dog_source_reason ON conflicts(dog_id,source,source_id,reason) NULLS NOT DISTINCT;
CREATE TABLE IF NOT EXISTS conflict_value_decisions (
 dog_id bigint NOT NULL REFERENCES dogs,
 field text NOT NULL,
 accepted text NOT NULL,
 rejected text NOT NULL,
 PRIMARY KEY(dog_id,field,accepted,rejected)
);

-- Stable ordering for paginated dog listings.
CREATE INDEX IF NOT EXISTS dogs_name_id ON dogs(name,id);

-- A successful ancestor lookup is distinct from an observation: discovery
-- of a dog as somebody else's parent does not establish its own pedigree.
CREATE TABLE IF NOT EXISTS ancestor_index_cache (
 dog_id bigint PRIMARY KEY REFERENCES dogs ON DELETE CASCADE,
 source_scope text NOT NULL,
 indexed_at timestamptz NOT NULL,
 parents_indexed_at timestamptz
);
-- A new local catalogue import may provide evidence for any existing dog.
-- Include the revision in the cache scope rather than guessing which dogs
-- an upload affects, and preserve the revision observed before each lookup.
CREATE TABLE IF NOT EXISTS ancestor_cache_revision (
 id int PRIMARY KEY CHECK(id=1), revision bigint NOT NULL DEFAULT 0
);
INSERT INTO ancestor_cache_revision(id) VALUES(1) ON CONFLICT DO NOTHING;

-- Human-assisted lookups are separate from automatic jobs. One task per
-- selected branch/dog/direction/provider, including across scheduled runs.
CREATE TABLE IF NOT EXISTS manual_queries (
 id bigserial PRIMARY KEY,
 root_id bigint NOT NULL REFERENCES roots(dog_id) ON DELETE CASCADE,
 dog_id bigint NOT NULL REFERENCES dogs,
 job_id bigint NOT NULL,
 run bigint NOT NULL,
 depth int NOT NULL CHECK(depth>=0),
 direction text NOT NULL CHECK(direction IN ('self','up','down','up-offspring')),
 source text NOT NULL,
 reason text NOT NULL,
 links jsonb NOT NULL DEFAULT '[]',
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','done','dismissed')),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(root_id,dog_id,direction,source)
);
CREATE INDEX IF NOT EXISTS manual_queries_pending ON manual_queries(state,updated_at,id);

CREATE INDEX IF NOT EXISTS manual_queries_pending_dog_source ON manual_queries(dog_id,source,id) WHERE state='pending';

-- Coverage is computed from the current canonical pedigree, not from stale
-- per-source failure messages. Keep pending tasks intact so additional
-- evidence can be requested and hidden tasks can reappear when data changes.
CREATE INDEX IF NOT EXISTS registrations_dog ON registrations(dog_id);
CREATE INDEX IF NOT EXISTS observations_dog ON observations(dog_id);
CREATE INDEX IF NOT EXISTS conflicts_unresolved_dog ON conflicts(dog_id) WHERE NOT resolved;

CREATE OR REPLACE VIEW manual_query_coverage AS
 SELECT m.*,
 CASE
  -- Every ancestor job needs only that dog's direct parents. Deeper
  -- generations have their own jobs. Known parents cover this job even
  -- when evidence disagrees: parent and other field conflicts belong in
  -- Review conflicts, not duplicate manual ancestor requests.
  WHEN m.direction IN ('up','up-offspring') AND d.sire_id IS NOT NULL AND d.dam_id IS NOT NULL
   THEN 'Both parents are already indexed.'
  -- For profile-only or generation-boundary jobs, unresolved identity
  -- evidence can still require additional manual verification.
  WHEN EXISTS(SELECT 1 FROM conflicts c WHERE c.dog_id=m.dog_id AND NOT c.resolved) THEN ''
  -- At generation boundaries (or a profile-only job), no further
  -- relationships were requested. Require sufficient indexed identity.
  WHEN (m.direction='self'
    OR (m.direction IN ('up','up-offspring') AND r.ancestor_limit>0 AND m.depth>=r.ancestor_limit)
    OR (m.direction='down' AND r.offspring_limit>0 AND m.depth>=r.offspring_limit))
   AND d.dob IS NOT NULL AND d.sex<>''
   AND (EXISTS(SELECT 1 FROM registrations reg WHERE reg.dog_id=d.id)
     OR EXISTS(SELECT 1 FROM observations o WHERE o.dog_id=d.id))
   THEN 'Profile identity is already indexed; no further generations requested.'
  -- A known child is not proof of a complete offspring list.
  ELSE ''
 END AS coverage
 FROM manual_queries m JOIN dogs d ON d.id=m.dog_id JOIN roots r ON r.dog_id=m.root_id;

-- Human identity decisions apply to a particular candidate profile and
-- selected dog. Remember the identity fields so changed reports can be reviewed.
CREATE TABLE IF NOT EXISTS conflict_identity_decisions (
 dog_id bigint NOT NULL REFERENCES dogs,
 source text NOT NULL,
 source_id text NOT NULL,
 ref jsonb NOT NULL,
 decision text NOT NULL CHECK(decision IN ('merge','separate')),
 target_id bigint NOT NULL REFERENCES dogs,
 decided_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(dog_id,source,source_id)
);

-- Audit compatible, explicitly confirmed canonical duplicate consolidations.
CREATE TABLE IF NOT EXISTS dog_merge_history (
 absorbed_id bigint PRIMARY KEY,
 survivor_id bigint NOT NULL,
 conflict_id bigint NOT NULL,
 absorbed_snapshot jsonb NOT NULL,
 survivor_snapshot jsonb NOT NULL,
 merged_at timestamptz NOT NULL DEFAULT now()
);
