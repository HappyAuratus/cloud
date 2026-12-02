package store_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/wanglongan587/cloud/v2-server/internal/store"
)

func (f *squadFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if e := f.db.QueryRow(f.ctx, query, args...).Scan(&n); e != nil {
		t.Fatal(e)
	}
	return n
}

// Any signed-in user creates a team and owns it, with the content every workspace gets; starter
// skills go to an account once, whichever team it is in (self-serve teams D1, D6).
func TestCreateTeamMakesTheCreatorItsOwner(t *testing.T) {
	f := newSquadFixture(t)
	first := f.outsider(t, "first")
	team, e := f.store.CreateTeam(f.ctx, first, "研发部", "")
	if e != nil || team.ID == "" || team.Name != "研发部" || team.Role != store.RoleOwner || team.Status != "active" {
		t.Fatalf("team = %+v %v", team, e)
	}
	if f.member(t, team.ID, first) != store.RoleOwner {
		t.Fatal("creator is not the owner")
	}
	if n := f.count(t, `SELECT count(*) FROM v2_spaces WHERE tenant_id = $1 AND name = $2`, team.ID, store.WorkspaceSpaceName); n != 1 {
		t.Fatalf("spaces = %d", n)
	}
	if n := f.count(t, `SELECT count(*) FROM v2_space_agents WHERE tenant_id = $1`, team.ID); n != len(store.BundledAgents) {
		t.Fatalf("agents = %d", n)
	}
	skills := f.count(t, `SELECT count(*) FROM v2_skills WHERE tenant_id = $1 AND user_id = $2`, team.ID, first)
	if skills == 0 {
		t.Fatal("first team got no starter skills")
	}

	// A second team, even with the same name, is another team; the account's skills are not repeated.
	second, e := f.store.CreateTeam(f.ctx, first, "研发部", "")
	if e != nil || second.ID == team.ID {
		t.Fatalf("second = %+v %v", second, e)
	}
	if n := f.count(t, `SELECT count(*) FROM v2_skills WHERE tenant_id = $1`, second.ID); n != 0 {
		t.Fatalf("starter skills handed out twice: %d", n)
	}
	if tenants, e := f.store.Tenants(f.ctx, first); e != nil || len(tenants) != 2 {
		t.Fatalf("tenants = %v %v", tenants, e)
	}
}

func TestCreateTeamIsIdempotentPerKey(t *testing.T) {
	f := newSquadFixture(t)
	user := f.outsider(t, "user")
	team, e := f.store.CreateTeam(f.ctx, user, "研发部", "k1")
	if e != nil {
		t.Fatal(e)
	}
	again, e := f.store.CreateTeam(f.ctx, user, "研发部", "k1")
	if e != nil || again != team {
		t.Fatalf("retry = %+v %v, want %+v", again, e, team)
	}
	if _, e := f.store.CreateTeam(f.ctx, user, "运维部", "k1"); !errors.Is(e, store.ErrKeyReused) {
		t.Fatalf("key reused for another name = %v", e)
	}
	// The key is the user's own: someone else's identical key creates their own team.
	other := f.outsider(t, "other")
	if theirs, e := f.store.CreateTeam(f.ctx, other, "研发部", "k1"); e != nil || theirs.ID == team.ID {
		t.Fatalf("other user's key = %+v %v", theirs, e)
	}
	if n := f.count(t, `SELECT count(*) FROM memberships WHERE user_id = $1`, user); n != 1 {
		t.Fatalf("memberships = %d", n)
	}
}

// Replaying a key after leaving the team it created creates nothing and shows nothing of the
// team: ErrTeamLeft. Reusing it for another name is still ErrKeyReused.
func TestReplayAfterLeavingTheCreatedTeam(t *testing.T) {
	f := newSquadFixture(t)
	creator, heir := f.outsider(t, "creator"), f.outsider(t, "heir")
	team, e := f.store.CreateTeam(f.ctx, creator, "研发部", "k1")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := f.db.Exec(f.ctx, `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'owner')`, team.ID, heir); e != nil {
		t.Fatal(e)
	}
	if e := f.store.RemoveMember(f.ctx, team.ID, creator); e != nil {
		t.Fatal(e)
	}
	if e := f.store.RenameTenant(f.ctx, team.ID, "平台部"); e != nil {
		t.Fatal(e)
	}
	tenants := f.count(t, `SELECT count(*) FROM tenants`)
	if got, e := f.store.CreateTeam(f.ctx, creator, "研发部", "k1"); !errors.Is(e, store.ErrTeamLeft) || got != (store.Tenant{}) {
		t.Fatalf("replay after leaving = %+v %v", got, e)
	}
	if _, e := f.store.CreateTeam(f.ctx, creator, "运维部", "k1"); !errors.Is(e, store.ErrKeyReused) {
		t.Fatalf("key reused for another name after leaving = %v", e)
	}
	if n := f.count(t, `SELECT count(*) FROM tenants`); n != tenants || f.member(t, team.ID, creator) != "" {
		t.Fatalf("replay created or rejoined: tenants %d -> %d", tenants, n)
	}
	// A new key still creates a new team.
	if again, e := f.store.CreateTeam(f.ctx, creator, "研发部", "k2"); e != nil || again.ID == team.ID {
		t.Fatalf("new key = %+v %v", again, e)
	}
}

// Retries of one key racing each other create one team and all get it back.
func TestConcurrentRetriesOfOneKeyCreateOneTeam(t *testing.T) {
	f := newSquadFixture(t)
	user := f.outsider(t, "user")
	const n = 8
	teams := make([]store.Tenant, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			teams[i], errs[i] = f.store.CreateTeam(f.ctx, user, "研发部", "same-key")
		}()
	}
	close(start)
	wg.Wait()
	for i := range n {
		if errs[i] != nil || teams[i].ID != teams[0].ID {
			t.Fatalf("retry %d = %+v %v, want %+v", i, teams[i], errs[i], teams[0])
		}
	}
	if c := f.count(t, `SELECT count(*) FROM memberships WHERE user_id = $1`, user); c != 1 {
		t.Fatalf("teams created = %d", c)
	}
}

// Core cases 1 and 2: creating a team is one transaction. The failure is deferred to commit, after
// every write including the idempotency record, so nothing of it stays: no team, membership, space,
// Agent or idempotency record, and a retry with the same key creates the team once.
func TestCreateTeamLeavesNothingWhenInitializationFails(t *testing.T) {
	f := newSquadFixture(t)
	user := f.outsider(t, "user")
	tenants := f.count(t, `SELECT count(*) FROM tenants`)
	spaces := f.count(t, `SELECT count(*) FROM v2_spaces`)
	if _, e := f.db.Exec(f.ctx, `
		CREATE FUNCTION refuse_skill() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'skill refused'; END $$;
		CREATE CONSTRAINT TRIGGER refuse_skill AFTER INSERT ON v2_skills
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_skill()`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.CreateTeam(f.ctx, user, "研发部", "k1"); e == nil || !strings.Contains(e.Error(), "skill refused") {
		t.Fatalf("create with a failing step = %v", e)
	}
	for what, n := range map[string]int{
		"teams":       f.count(t, `SELECT count(*) FROM tenants`) - tenants,
		"memberships": f.count(t, `SELECT count(*) FROM memberships WHERE user_id = $1`, user),
		"spaces":      f.count(t, `SELECT count(*) FROM v2_spaces`) - spaces,
		"agents":      f.count(t, `SELECT count(*) FROM v2_space_agents WHERE tenant_id NOT IN (SELECT tenant_id FROM memberships)`),
		"creations":   f.count(t, `SELECT count(*) FROM v2_team_creations WHERE user_id = $1`, user),
	} {
		if n != 0 {
			t.Fatalf("a failed creation left %d %s", n, what)
		}
	}
	if _, e := f.db.Exec(f.ctx, `DROP TRIGGER refuse_skill ON v2_skills`); e != nil {
		t.Fatal(e)
	}
	team, e := f.store.CreateTeam(f.ctx, user, "研发部", "k1")
	if e != nil || f.member(t, team.ID, user) != store.RoleOwner {
		t.Fatalf("retry = %+v %v", team, e)
	}
	if n := f.count(t, `SELECT count(*) FROM v2_skills WHERE tenant_id = $1 AND user_id = $2`, team.ID, user); n == 0 {
		t.Fatal("the retried team got no starter skills")
	}
}

// Concurrent creations by an account that never got starter skills hand them out once.
func TestConcurrentTeamCreationSeedsStarterSkillsOnce(t *testing.T) {
	f := newSquadFixture(t)
	user := f.outsider(t, "racer")
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = f.store.CreateTeam(f.ctx, user, "并发", "")
		}()
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if n := f.count(t, `SELECT count(*) FROM memberships WHERE user_id = $1 AND role = 'owner'`, user); n != len(errs) {
		t.Fatalf("teams = %d", n)
	}
	if n := f.count(t, `SELECT count(DISTINCT tenant_id) FROM v2_skills WHERE user_id = $1`, user); n != 1 {
		t.Fatalf("starter skills landed in %d teams", n)
	}
}

func TestRenameTeam(t *testing.T) {
	f := newSquadFixture(t)
	user := f.outsider(t, "user")
	team, e := f.store.CreateTeam(f.ctx, user, "旧名", "")
	if e != nil {
		t.Fatal(e)
	}
	if e := f.store.RenameTenant(f.ctx, team.ID, "新名"); e != nil {
		t.Fatal(e)
	}
	if tenants, e := f.store.Tenants(f.ctx, user); e != nil || tenants[0].Name != "新名" {
		t.Fatalf("tenants = %v %v", tenants, e)
	}
	if e := f.store.RenameTenant(f.ctx, "00000000-0000-0000-0000-000000000000", "x"); !errors.Is(e, store.ErrNotFound) {
		t.Fatalf("unknown team = %v", e)
	}
	for _, bad := range []string{"", "   ", string(make([]rune, store.MaxTeamNameRunes+1))} {
		if _, e := store.NormalizeTeamName(bad); !errors.Is(e, store.ErrInvalidTeamName) {
			t.Fatalf("name %q = %v", bad, e)
		}
	}
}

// A team always keeps one owner: demoting, leaving or removing the last one is refused, and two
// owners demoting each other at once cannot both succeed (self-serve teams D3).
func TestTeamAlwaysKeepsAnOwner(t *testing.T) {
	f := newSquadFixture(t)
	a := f.outsider(t, "a")
	team, e := f.store.CreateTeam(f.ctx, a, "团队", "")
	if e != nil {
		t.Fatal(e)
	}
	b, c := f.outsider(t, "b"), f.outsider(t, "c")
	for _, u := range []string{b, c} {
		if _, e := f.db.Exec(f.ctx, `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'member')`, team.ID, u); e != nil {
			t.Fatal(e)
		}
	}
	if e := f.store.SetMemberRole(f.ctx, team.ID, a, store.RoleMember); !errors.Is(e, store.ErrLastOwner) {
		t.Fatalf("demote last owner = %v", e)
	}
	if e := f.store.RemoveMember(f.ctx, team.ID, a); !errors.Is(e, store.ErrLastOwner) {
		t.Fatalf("last owner leaves = %v", e)
	}
	if e := f.store.SetMemberRole(f.ctx, team.ID, b, store.RoleOwner); e != nil || f.member(t, team.ID, b) != store.RoleOwner {
		t.Fatalf("promote = %v", e)
	}
	if e := f.store.SetMemberRole(f.ctx, team.ID, "00000000-0000-0000-0000-000000000000", store.RoleOwner); !errors.Is(e, store.ErrNotFound) {
		t.Fatalf("unknown member = %v", e)
	}

	// Two owners demoting each other concurrently: one wins, the team keeps an owner.
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i, target := range []string{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = f.store.SetMemberRole(f.ctx, team.ID, target, store.RoleMember)
		}()
	}
	wg.Wait()
	if n := f.count(t, `SELECT count(*) FROM memberships WHERE tenant_id = $1 AND role = 'owner'`, team.ID); n != 1 {
		t.Fatalf("owners after concurrent demotion = %d (%v)", n, results)
	}
	// A member leaves; the account stays.
	if e := f.store.RemoveMember(f.ctx, team.ID, c); e != nil || f.member(t, team.ID, c) != "" {
		t.Fatalf("leave = %v", e)
	}
}

// A member who is not an owner confirms an owner link and takes over in one step; opening it
// changes nothing, and a member link is never used up by a member (self-serve teams D4).
func TestOwnerLinkLetsAMemberTakeOver(t *testing.T) {
	f := newSquadFixture(t)
	owner := f.outsider(t, "owner")
	team, e := f.store.CreateTeam(f.ctx, owner, "团队", "")
	if e != nil {
		t.Fatal(e)
	}
	member, other := f.outsider(t, "member"), f.outsider(t, "other")
	for _, u := range []string{member, other} {
		if _, e := f.db.Exec(f.ctx, `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'member')`, team.ID, u); e != nil {
			t.Fatal(e)
		}
	}
	// The only owner is disabled; the deployer runs admin-invite for this team.
	if _, e := f.db.Exec(f.ctx, `UPDATE users SET status = 'disabled' WHERE id = $1`, owner); e != nil {
		t.Fatal(e)
	}
	if teams, e := f.store.AdminTenants(f.ctx); e != nil || teams[0].Owners != 0 {
		t.Fatalf("teams = %+v %v", teams, e)
	}
	token, e := f.store.CreateOwnerInvite(f.ctx, team.ID)
	if e != nil {
		t.Fatal(e)
	}
	p, e := f.store.PreviewInvite(f.ctx, token, member)
	if e != nil || !p.AlreadyMember || !p.CanTakeOver || p.State != store.InviteActive || f.member(t, team.ID, member) != store.RoleMember {
		t.Fatalf("preview = %+v %v", p, e)
	}
	if _, e := f.store.AcceptInvite(f.ctx, token, member); e != nil || f.member(t, team.ID, member) != store.RoleOwner {
		t.Fatalf("take over = %v", e)
	}
	// The link is used up: another member cannot take over with it, and the preview says so.
	var unavailable store.InviteUnavailableError
	if _, e := f.store.AcceptInvite(f.ctx, token, other); !errors.As(e, &unavailable) || unavailable.Reason != store.InviteUsed || f.member(t, team.ID, other) != store.RoleMember {
		t.Fatalf("second take over = %v", e)
	}
	if p, e := f.store.PreviewInvite(f.ctx, token, other); e != nil || p.CanTakeOver {
		t.Fatalf("used link preview = %+v %v", p, e)
	}
	// An expired owner link changes no role.
	expired, e := f.store.CreateOwnerInvite(f.ctx, team.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := f.db.Exec(f.ctx, `UPDATE v2_invite_links SET expires_at = now() - interval '1 second' WHERE used_at IS NULL AND role = 'owner'`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.AcceptInvite(f.ctx, expired, other); !errors.As(e, &unavailable) || f.member(t, team.ID, other) != store.RoleMember {
		t.Fatalf("expired take over = %v", e)
	}
	// An owner opening an owner link, and a member opening a member link, just get the team back.
	again, e := f.store.CreateOwnerInvite(f.ctx, team.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.AcceptInvite(f.ctx, again, member); e != nil {
		t.Fatal(e)
	}
	_, memberToken, e := f.store.CreateInviteLink(f.ctx, team.ID, member, "")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.AcceptInvite(f.ctx, memberToken, other); e != nil {
		t.Fatal(e)
	}
	if n := f.count(t, `SELECT count(*) FROM v2_invite_links WHERE tenant_id = $1 AND used_at IS NULL AND expires_at > now()`, team.ID); n != 2 {
		t.Fatalf("unused links = %d, want the owner's and the member link", n)
	}
}

// A disabled or deleted owner cannot manage the team, so it does not count: after admin-invite
// recovery the new owner is the only one who can, and may neither leave nor step down until another
// active owner exists. The disabled owner can still be demoted or removed (self-serve teams D3).
func TestRecoveredOwnerKeepsTheTeamManaged(t *testing.T) {
	f := newSquadFixture(t)
	gone := f.outsider(t, "gone")
	team, e := f.store.CreateTeam(f.ctx, gone, "团队", "")
	if e != nil {
		t.Fatal(e)
	}
	heir, other := f.outsider(t, "heir"), f.outsider(t, "other")
	for _, u := range []string{heir, other} {
		if _, e := f.db.Exec(f.ctx, `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'member')`, team.ID, u); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := f.db.Exec(f.ctx, `UPDATE users SET status = 'disabled' WHERE id = $1`, gone); e != nil {
		t.Fatal(e)
	}
	token, e := f.store.CreateOwnerInvite(f.ctx, team.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.AcceptInvite(f.ctx, token, heir); e != nil || f.member(t, team.ID, heir) != store.RoleOwner {
		t.Fatalf("take over = %v", e)
	}
	if e := f.store.RemoveMember(f.ctx, team.ID, heir); !errors.Is(e, store.ErrLastOwner) {
		t.Fatalf("recovered owner leaves = %v", e)
	}
	if e := f.store.SetMemberRole(f.ctx, team.ID, heir, store.RoleMember); !errors.Is(e, store.ErrLastOwner) {
		t.Fatalf("recovered owner steps down = %v", e)
	}
	// A soft-deleted owner does not count either.
	if _, e := f.db.Exec(f.ctx, `UPDATE users SET status = 'active', deleted_at = now() WHERE id = $1`, gone); e != nil {
		t.Fatal(e)
	}
	if e := f.store.RemoveMember(f.ctx, team.ID, heir); !errors.Is(e, store.ErrLastOwner) {
		t.Fatalf("recovered owner leaves beside a deleted owner = %v", e)
	}
	if e := f.store.SetMemberRole(f.ctx, team.ID, gone, store.RoleMember); e != nil {
		t.Fatalf("demote the deleted owner = %v", e)
	}
	if e := f.store.RemoveMember(f.ctx, team.ID, gone); e != nil {
		t.Fatalf("remove the deleted owner = %v", e)
	}
	// Once another active owner exists, the recovered owner may leave.
	if e := f.store.SetMemberRole(f.ctx, team.ID, other, store.RoleOwner); e != nil {
		t.Fatal(e)
	}
	if e := f.store.RemoveMember(f.ctx, team.ID, heir); e != nil || f.member(t, team.ID, heir) != "" {
		t.Fatalf("leave with another owner = %v", e)
	}
}

// While a team has no owner who can sign in, nobody may leave it: the member who would take over
// through admin-invite recovery must still be there. Once recovered, members leave as usual (D3).
func TestNobodyLeavesATeamWithoutAnActiveOwner(t *testing.T) {
	f := newSquadFixture(t)
	gone := f.outsider(t, "gone")
	team, e := f.store.CreateTeam(f.ctx, gone, "团队", "")
	if e != nil {
		t.Fatal(e)
	}
	heir, leaver := f.outsider(t, "heir"), f.outsider(t, "leaver")
	for _, u := range []string{heir, leaver} {
		if _, e := f.db.Exec(f.ctx, `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'member')`, team.ID, u); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := f.db.Exec(f.ctx, `UPDATE users SET status = 'disabled' WHERE id = $1`, gone); e != nil {
		t.Fatal(e)
	}
	if e := f.store.RemoveMember(f.ctx, team.ID, leaver); !errors.Is(e, store.ErrLastOwner) || f.member(t, team.ID, leaver) != store.RoleMember {
		t.Fatalf("leave before recovery = %v", e)
	}
	token, e := f.store.CreateOwnerInvite(f.ctx, team.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.AcceptInvite(f.ctx, token, heir); e != nil {
		t.Fatal(e)
	}
	if e := f.store.RemoveMember(f.ctx, team.ID, leaver); e != nil || f.member(t, team.ID, leaver) != "" {
		t.Fatalf("leave after recovery = %v", e)
	}
}

// waitForLockWait returns once another session waits on tx's row lock, or fails when done closes
// first (the other session did not wait at all).
func waitForLockWait(t *testing.T, ctx context.Context, tx pgx.Tx, done <-chan struct{}) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			t.Fatal("the other session finished without waiting on the uncommitted change")
		default:
		}
		var waiting int
		if e := tx.QueryRow(ctx, `
			SELECT count(*) FROM pg_locks
			WHERE NOT granted AND locktype = 'transactionid'
				AND transactionid::text = (txid_current() % 4294967296)::text`).Scan(&waiting); e != nil {
			t.Fatal(e)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the other session never waited on the uncommitted change")
}

// A member confirming an owner link while their membership is being deleted still ends up an
// owner: the takeover's UPDATE waits for the delete, finds no row, and the link admits them anew in
// the same transaction that uses it up.
func TestOwnerLinkTakeoverSurvivesAConcurrentLeave(t *testing.T) {
	f := newSquadFixture(t)
	owner := f.outsider(t, "owner")
	team, e := f.store.CreateTeam(f.ctx, owner, "团队", "")
	if e != nil {
		t.Fatal(e)
	}
	member := f.outsider(t, "member")
	if _, e := f.db.Exec(f.ctx, `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'member')`, team.ID, member); e != nil {
		t.Fatal(e)
	}
	token, e := f.store.CreateOwnerInvite(f.ctx, team.ID)
	if e != nil {
		t.Fatal(e)
	}
	leave, e := f.db.Begin(f.ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer leave.Rollback(f.ctx)
	if _, e := leave.Exec(f.ctx, `DELETE FROM memberships WHERE tenant_id = $1 AND user_id = $2`, team.ID, member); e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	var accepted error
	go func() {
		defer close(done)
		_, accepted = f.store.AcceptInvite(f.ctx, token, member)
	}()
	waitForLockWait(t, f.ctx, leave, done)
	if e := leave.Commit(f.ctx); e != nil {
		t.Fatal(e)
	}
	<-done
	if accepted != nil || f.member(t, team.ID, member) != store.RoleOwner {
		t.Fatalf("takeover across a concurrent leave = %v, role %q", accepted, f.member(t, team.ID, member))
	}
	if n := f.count(t, `SELECT count(*) FROM v2_invite_links WHERE tenant_id = $1 AND role = 'owner' AND used_by = $2`, team.ID, member); n != 1 {
		t.Fatalf("used owner links = %d", n)
	}
}

// An owner leaving or stepping down waits for another owner's uncommitted leave or demotion and
// then sees it: two owners cannot both go and leave the team without one (D3).
func TestOwnerChangesWaitForEachOther(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change string
		act    func(f *squadFixture, team, user string) error
	}{
		{"leave after leave", `DELETE FROM memberships WHERE tenant_id = $1 AND user_id = $2`,
			func(f *squadFixture, team, user string) error { return f.store.RemoveMember(f.ctx, team, user) }},
		{"leave after demotion", `UPDATE memberships SET role = 'member' WHERE tenant_id = $1 AND user_id = $2`,
			func(f *squadFixture, team, user string) error { return f.store.RemoveMember(f.ctx, team, user) }},
		{"demotion after leave", `DELETE FROM memberships WHERE tenant_id = $1 AND user_id = $2`,
			func(f *squadFixture, team, user string) error {
				return f.store.SetMemberRole(f.ctx, team, user, store.RoleMember)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSquadFixture(t)
			a := f.outsider(t, "a")
			team, e := f.store.CreateTeam(f.ctx, a, "团队", "")
			if e != nil {
				t.Fatal(e)
			}
			b := f.outsider(t, "b")
			if _, e := f.db.Exec(f.ctx, `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'owner')`, team.ID, b); e != nil {
				t.Fatal(e)
			}
			other, e := f.db.Begin(f.ctx)
			if e != nil {
				t.Fatal(e)
			}
			defer other.Rollback(f.ctx)
			if _, e := other.Exec(f.ctx, tc.change, team.ID, b); e != nil {
				t.Fatal(e)
			}
			done := make(chan struct{})
			var got error
			go func() {
				defer close(done)
				got = tc.act(f, team.ID, a)
			}()
			waitForLockWait(t, f.ctx, other, done)
			if e := other.Commit(f.ctx); e != nil {
				t.Fatal(e)
			}
			<-done
			if !errors.Is(got, store.ErrLastOwner) || f.member(t, team.ID, a) != store.RoleOwner {
				t.Fatalf("second owner change = %v, role %q", got, f.member(t, team.ID, a))
			}
		})
	}
}

// Startup acts as the preset account while it is still in the demo team, and otherwise as another
// active member, owners first (self-serve teams D6).
func TestDemoBootstrapMemberOutlivesTheFirstPreset(t *testing.T) {
	f := newSquadFixture(t)
	preset := store.Preset{Users: []store.PresetUser{
		{Email: "p@demo.test", DisplayName: "P", Role: store.RoleOwner},
		{Email: "q@demo.test", DisplayName: "Q", Role: store.RoleMember},
		{Email: "r@demo.test", DisplayName: "R", Role: store.RoleMember},
	}}
	if e := f.store.SeedUsers(f.ctx, preset); e != nil {
		t.Fatal(e)
	}
	id := func(email string) string {
		u, e := f.store.UserByEmail(f.ctx, email)
		if e != nil {
			t.Fatal(e)
		}
		return u.ID
	}
	p, r := id("p@demo.test"), id("r@demo.test")
	demo := tenantOf(t, f, p)
	if u, e := f.store.DemoBootstrapMember(f.ctx, "p@demo.test"); e != nil || u.ID != p {
		t.Fatalf("bootstrap = %+v %v", u, e)
	}
	if e := f.store.SetMemberRole(f.ctx, demo, r, store.RoleOwner); e != nil {
		t.Fatal(e)
	}
	if e := f.store.RemoveMember(f.ctx, demo, p); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.DemoMemberByEmail(f.ctx, "p@demo.test"); !errors.Is(e, store.ErrNotFound) {
		t.Fatalf("left preset still a demo member: %v", e)
	}
	if u, e := f.store.DemoBootstrapMember(f.ctx, "p@demo.test"); e != nil || u.ID != r {
		t.Fatalf("bootstrap after the first preset left = %+v %v, want the remaining owner", u, e)
	}
	if _, e := f.db.Exec(f.ctx, `UPDATE tenants SET status = 'suspended' WHERE id = $1`, demo); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.DemoBootstrapMember(f.ctx, "p@demo.test"); !errors.Is(e, store.ErrNotFound) {
		t.Fatalf("suspended demo team = %v", e)
	}
}

// The startup preset seats an account only when it first creates it, in the demo team found by its
// flag: leaving and role changes survive restarts, and a renamed demo team or a team with its old
// name does not mislead it (self-serve teams D3, D7).
func TestPresetSeatsAnAccountOnlyOnce(t *testing.T) {
	f := newSquadFixture(t)
	preset := store.Preset{Users: []store.PresetUser{
		{Email: "p@demo.test", DisplayName: "P", Role: store.RoleOwner},
		{Email: "q@demo.test", DisplayName: "Q", Role: store.RoleMember},
		{Email: "r@demo.test", DisplayName: "R", Role: store.RoleMember},
	}}
	if e := f.store.SeedUsers(f.ctx, preset); e != nil {
		t.Fatal(e)
	}
	id := func(email string) string {
		u, e := f.store.UserByEmail(f.ctx, email)
		if e != nil {
			t.Fatal(e)
		}
		return u.ID
	}
	p, q, r := id("p@demo.test"), id("q@demo.test"), id("r@demo.test")
	demo := tenantOf(t, f, p)
	if e := f.store.SetMemberRole(f.ctx, demo, r, store.RoleOwner); e != nil {
		t.Fatal(e)
	}
	if e := f.store.SetMemberRole(f.ctx, demo, p, store.RoleMember); e != nil {
		t.Fatal(e)
	}
	if e := f.store.RemoveMember(f.ctx, demo, q); e != nil {
		t.Fatal(e)
	}
	if e := f.store.RenameTenant(f.ctx, demo, "改名后的团队"); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.CreateTeam(f.ctx, r, store.DemoTenant, ""); e != nil {
		t.Fatal(e)
	}

	preset.Users[0].DisplayName = "P2"
	preset.Users = append(preset.Users, store.PresetUser{Email: "s@demo.test", DisplayName: "S", Role: store.RoleMember})
	if e := f.store.SeedUsers(f.ctx, preset); e != nil {
		t.Fatal(e)
	}
	if role := f.member(t, demo, p); role != store.RoleMember {
		t.Fatalf("demoted preset owner after restart = %q", role)
	}
	if role := f.member(t, demo, q); role != "" {
		t.Fatalf("preset member who left is back as %q", role)
	}
	if u, e := f.store.UserByEmail(f.ctx, "p@demo.test"); e != nil || u.DisplayName != "P2" {
		t.Fatalf("display name = %+v %v", u, e)
	}
	s := id("s@demo.test")
	if tenants, e := f.store.Tenants(f.ctx, s); e != nil || len(tenants) != 1 || tenants[0].ID != demo || !tenants[0].Demo {
		t.Fatalf("new preset account landed in %+v %v", tenants, e)
	}
	if _, e := f.store.DemoMemberByEmail(f.ctx, "s@demo.test"); e != nil {
		t.Fatalf("demo member = %v", e)
	}
}
