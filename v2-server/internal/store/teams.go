package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// MaxTeamNameRunes bounds a team's display name.
const MaxTeamNameRunes = 64

// ErrInvalidTeamName reports a team name that is blank or too long.
var ErrInvalidTeamName = errors.New("invalid team name")

// ErrTeamLeft reports replaying a team creation whose creator no longer belongs to that team. The
// key stays used, so the replay creates nothing, and the team's current state is not shown to
// someone who has left it.
var ErrTeamLeft = errors.New("left the team this key created")

// NormalizeTeamName trims a team name and checks it is neither blank nor too long. Names are display
// only and may repeat (self-serve teams D7).
func NormalizeTeamName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxTeamNameRunes {
		return "", ErrInvalidTeamName
	}
	return name, nil
}

// ensureDemoTenant returns the development demo team, creating it on the first preset write. It is
// found by its flag, not its name: names repeat and can be changed.
func ensureDemoTenant(ctx context.Context, tx pgx.Tx) (string, error) {
	var id string
	if e := tx.QueryRow(ctx, `
		INSERT INTO tenants (name, demo) VALUES ($1, true)
		ON CONFLICT (demo) WHERE demo DO UPDATE SET demo = true
		RETURNING id`, DemoTenant).Scan(&id); e != nil {
		return "", fmt.Errorf("ensure demo tenant: %w", e)
	}
	return id, nil
}

// CreateTeam creates a team for a signed-in user, who becomes its owner in the same transaction,
// together with the content every new workspace gets: the default space and bundled Agents, and
// the user's starter skills unless the account already received them (they are handed out once per
// account). A non-empty key makes it idempotent per user: the same key returns the team it first
// created, reusing it for another name is ErrKeyReused, and replaying it after the user left or
// was removed from that team is ErrTeamLeft. The name must be normalized already.
func (s *Store) CreateTeam(ctx context.Context, user, name, key string) (Tenant, error) {
	t := Tenant{Name: name, Status: "active", Role: RoleOwner}
	e := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if key != "" {
			// Serialize retries of one key so they cannot both create a team.
			if _, e := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || ':' || $2, 0))`, user, key); e != nil {
				return fmt.Errorf("lock team creation: %w", e)
			}
			var prior string
			e := tx.QueryRow(ctx, `
				SELECT c.name, t.id, t.name, t.status, COALESCE(m.role, '')
				FROM v2_team_creations c
				JOIN tenants t ON t.id = c.tenant_id
				LEFT JOIN memberships m ON m.tenant_id = t.id AND m.user_id = c.user_id
				WHERE c.user_id = $1 AND c.idempotency_key = $2`, user, key).Scan(&prior, &t.ID, &t.Name, &t.Status, &t.Role)
			if e == nil {
				if prior != name {
					return ErrKeyReused
				}
				if t.Role == "" {
					return ErrTeamLeft
				}
				return nil
			}
			if !errors.Is(e, pgx.ErrNoRows) {
				return fmt.Errorf("read team creation: %w", e)
			}
		}
		if e := tx.QueryRow(ctx, `INSERT INTO tenants (name) VALUES ($1) RETURNING id`, name).Scan(&t.ID); e != nil {
			return fmt.Errorf("create team: %w", e)
		}
		if _, e := tx.Exec(ctx, `
			INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, $3)`, t.ID, user, RoleOwner); e != nil {
			return fmt.Errorf("join created team: %w", e)
		}
		if e := ensureWorkspaceSpace(ctx, tx, t.ID, user); e != nil {
			return e
		}
		if e := seedStarterSkills(ctx, tx, t.ID, user); e != nil {
			return e
		}
		if key != "" {
			if _, e := tx.Exec(ctx, `
				INSERT INTO v2_team_creations (user_id, idempotency_key, name, tenant_id)
				VALUES ($1, $2, $3, $4)`, user, key, name, t.ID); e != nil {
				return fmt.Errorf("record team creation: %w", e)
			}
		}
		return nil
	})
	if e != nil {
		return Tenant{}, e
	}
	return t, nil
}

// RenameTenant changes a team's display name; nothing else refers to it. The name must be
// normalized already. An unknown team is ErrNotFound.
func (s *Store) RenameTenant(ctx context.Context, tenant, name string) error {
	tag, e := s.pool.Exec(ctx, `UPDATE tenants SET name = $2 WHERE id = $1`, tenant, name)
	if e != nil {
		return fmt.Errorf("rename team: %w", e)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// lockOwners locks the team's owner rows and the target's row, in a fixed order, so two owners
// changing each other cannot both succeed; other members' rows stay free. It returns how many owners
// can still sign in (an owner whose account is disabled or deleted cannot manage the team, so it does
// not count), and the target's role and whether it is such an active owner. A target that is not a
// member is ErrNotFound.
func lockOwners(ctx context.Context, tx pgx.Tx, tenant, user string) (owners int, role string, activeOwner bool, e error) {
	rows, e := tx.Query(ctx, `
		SELECT m.user_id::text, m.role, u.status = 'active' AND u.deleted_at IS NULL
		FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.tenant_id = $1 AND (m.role = 'owner' OR m.user_id::text = $2)
		ORDER BY m.user_id FOR UPDATE OF m`, tenant, user)
	if e != nil {
		return 0, "", false, fmt.Errorf("lock memberships: %w", e)
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var id, r string
		var active bool
		if e := rows.Scan(&id, &r, &active); e != nil {
			return 0, "", false, fmt.Errorf("lock memberships: %w", e)
		}
		if r == RoleOwner && active {
			owners++
		}
		if id == user {
			found, role, activeOwner = true, r, r == RoleOwner && active
		}
	}
	if e := rows.Err(); e != nil {
		return 0, "", false, fmt.Errorf("lock memberships: %w", e)
	}
	if !found {
		return 0, "", false, ErrNotFound
	}
	return owners, role, activeOwner, nil
}

// SetMemberRole makes a member an owner or an owner a member. Demoting the team's last owner who can
// still sign in is ErrLastOwner, so a team always keeps one (self-serve teams D3). Unknown members
// are ErrNotFound.
func (s *Store) SetMemberRole(ctx context.Context, tenant, user, role string) error {
	if role != RoleOwner && role != RoleMember {
		return fmt.Errorf("role %q is not %s or %s", role, RoleOwner, RoleMember)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		owners, current, active, e := lockOwners(ctx, tx, tenant, user)
		if e != nil {
			return e
		}
		if current == role {
			return nil
		}
		if active && owners == 1 {
			return ErrLastOwner
		}
		if _, e := tx.Exec(ctx, `
			UPDATE memberships SET role = $3 WHERE tenant_id = $1 AND user_id = $2`, tenant, user, role); e != nil {
			return fmt.Errorf("set member role: %w", e)
		}
		return nil
	})
}

// AdminTenant is one team as the admin-invite command lists it.
type AdminTenant struct {
	ID     string
	Name   string
	Status string
	Owners int
	Demo   bool
}

// AdminTenants lists every team with its count of active owners, for the admin-invite command to
// pick one by id and to show which teams have lost their owners.
func (s *Store) AdminTenants(ctx context.Context) ([]AdminTenant, error) {
	rows, e := s.pool.Query(ctx, `
		SELECT t.id::text, t.name, t.status,
			(SELECT count(*) FROM memberships m JOIN users u ON u.id = m.user_id
				WHERE m.tenant_id = t.id AND m.role = 'owner'
					AND u.status = 'active' AND u.deleted_at IS NULL)::int,
			t.demo
		FROM tenants t ORDER BY t.name, t.id`)
	if e != nil {
		return nil, fmt.Errorf("list tenants: %w", e)
	}
	tenants, e := pgx.CollectRows(rows, pgx.RowToStructByPos[AdminTenant])
	if e != nil {
		return nil, fmt.Errorf("list tenants: %w", e)
	}
	return tenants, nil
}

// CreateOwnerInvite is the admin-invite command's write into an existing team: a one-time owner
// link. No HTTP route reaches it. An unknown team is ErrNotFound.
func (s *Store) CreateOwnerInvite(ctx context.Context, tenantID string) (string, error) {
	token, e := newInviteToken()
	if e != nil {
		return "", e
	}
	e = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var exists bool
		if e := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenants WHERE id::text = $1)`, tenantID).Scan(&exists); e != nil {
			return fmt.Errorf("look up tenant: %w", e)
		}
		if !exists {
			return ErrNotFound
		}
		return insertOwnerInvite(ctx, tx, tenantID, token)
	})
	return token, e
}

// CreateTenantWithOwnerInvite is the admin-invite command's write when no team exists yet: it
// creates the named team and a one-time owner link into it. The space is added when the first
// owner joins. The name must be normalized already.
func (s *Store) CreateTenantWithOwnerInvite(ctx context.Context, name string) (tenantID, token string, e error) {
	token, e = newInviteToken()
	if e != nil {
		return "", "", e
	}
	e = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if e := tx.QueryRow(ctx, `INSERT INTO tenants (name) VALUES ($1) RETURNING id`, name).Scan(&tenantID); e != nil {
			return fmt.Errorf("create tenant: %w", e)
		}
		return insertOwnerInvite(ctx, tx, tenantID, token)
	})
	return tenantID, token, e
}

func insertOwnerInvite(ctx context.Context, tx pgx.Tx, tenantID, token string) error {
	if _, e := tx.Exec(ctx, `
		INSERT INTO v2_invite_links (token_hash, tenant_id, role, expires_at)
		VALUES ($1, $2, 'owner', now() + $3::interval)`, hash(token), tenantID, OwnerInviteTTL.String()); e != nil {
		return fmt.Errorf("create owner invite: %w", e)
	}
	return nil
}
