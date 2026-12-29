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
CREATE TABLE IF NOT EXISTS jobs (
 id bigserial PRIMARY KEY, root_id bigint NOT NULL REFERENCES roots(dog_id) ON DELETE CASCADE,
 run bigint NOT NULL, dog_id bigint NOT NULL REFERENCES dogs, direction text NOT NULL CHECK(direction IN ('self','up','down','up-offspring')),
 depth int NOT NULL CHECK(depth>=0), state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','done','failed')),
 attempts int NOT NULL DEFAULT 0, available_at timestamptz NOT NULL DEFAULT now(),
 lease_until timestamptz, error text NOT NULL DEFAULT '', updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(root_id,run,dog_id,direction)
);
CREATE INDEX IF NOT EXISTS jobs_ready ON jobs(state,available_at);
