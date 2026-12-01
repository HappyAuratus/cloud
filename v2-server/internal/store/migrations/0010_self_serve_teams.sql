-- Self-serve teams: any signed-in user can create a team, so team names are display only and may
-- repeat. Dropping the unique name is safe because nothing renames or merges a team here; the
-- development demo team, which the startup preset and the demo seeder used to find by name, is
-- found by the demo flag instead (backfilled below). A deployment database has no demo team, so
-- its teams are never flagged even if one happens to carry the demo team's name.
ALTER TABLE tenants DROP CONSTRAINT tenants_name_key;
ALTER TABLE tenants ADD COLUMN demo boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX tenants_one_demo ON tenants (demo) WHERE demo;
UPDATE tenants SET demo = true
WHERE name = '演示团队'
	AND NOT EXISTS (SELECT 1 FROM v2_instance WHERE profile = 'deployment');

-- A team creation retried with the same Idempotency-Key returns the team the first request created.
-- The name is kept to refuse reusing a key for a different team.
CREATE TABLE v2_team_creations (
	user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	idempotency_key text NOT NULL,
	name            text NOT NULL,
	tenant_id       uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
	created_at      timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (user_id, idempotency_key)
);
