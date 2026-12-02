package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/wanglongan587/cloud/v2-server/internal/server"
)

func TestCreateTeamOverHTTP(t *testing.T) {
	f := newInviteFixture(t, server.Options{})
	if status, body := f.call("GET", "/auth/providers", nil, nil); status != 200 || body["selfServeTeams"] != true {
		t.Fatalf("providers = %d %v", status, body)
	}
	_, cookie := f.outsider("first")
	if status, body := f.call("POST", "/api/v2/tenants", nil, map[string]string{"name": "研发部"}); status != 401 {
		t.Fatalf("anonymous create = %d %v", status, body)
	}
	if status, body := f.call("POST", "/api/v2/tenants", cookie, map[string]string{"name": "  "}); status != 400 || body["code"] != "invalid_name" {
		t.Fatalf("blank name = %d %v", status, body)
	}
	if res, body := rawCall(t, "POST", f.srv.URL+"/api/v2/tenants", "https://evil.example", cookie, map[string]string{"name": "x"}); res.StatusCode != 403 || body["code"] != "origin_mismatch" {
		t.Fatalf("cross-site create = %d %v", res.StatusCode, body)
	}
	status, body := f.call("POST", "/api/v2/tenants", cookie, map[string]string{"name": " 研发部 "})
	team, _ := body["tenant"].(map[string]any)
	if status != 201 || team["name"] != "研发部" || team["role"] != "owner" {
		t.Fatalf("create = %d %v", status, body)
	}
	tid, _ := team["id"].(string)
	// The creator owns it: they can generate a member link and see the default space.
	if status, body := f.call("POST", "/api/v2/tenants/"+tid+"/invite-links", cookie, map[string]string{}); status != 201 {
		t.Fatalf("owner link = %d %v", status, body)
	}
	if status, body := f.call("GET", "/api/v1/tenants/"+tid+"/spaces", cookie, nil); status != 200 || len(body["items"].([]any)) != 1 {
		t.Fatalf("spaces = %d %v", status, body)
	}
	// The same name is another team; the creator now belongs to two.
	if status, _ := f.call("POST", "/api/v2/tenants", cookie, map[string]string{"name": "研发部"}); status != 201 || f.tenantsOf(cookie) != 2 {
		t.Fatalf("second team = %d, tenants = %d", status, f.tenantsOf(cookie))
	}
	// Renaming is the owner's; a non-member cannot tell the team exists.
	if status, body := f.call("PATCH", "/api/v2/tenants/"+tid, cookie, map[string]string{"name": "平台部"}); status != 200 || body["name"] != "平台部" {
		t.Fatalf("rename = %d %v", status, body)
	}
	if status, _ := f.call("PATCH", "/api/v2/tenants/"+tid, f.owner, map[string]string{"name": "x"}); status != 404 {
		t.Fatalf("outsider rename = %d", status)
	}
}

// Replaying a creation after leaving the team it made is 409 team_left, without the team's details.
func TestReplayAfterLeavingIsTeamLeft(t *testing.T) {
	f := newInviteFixture(t, server.Options{})
	_, cookie := f.outsider("creator")
	heir, _ := f.outsider("heir")
	create := func() (int, map[string]any) {
		t.Helper()
		req, e := http.NewRequest("POST", f.srv.URL+"/api/v2/tenants", strings.NewReader(`{"name":"研发部"}`))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "k1")
		req.AddCookie(cookie)
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	status, body := create()
	team, _ := body["tenant"].(map[string]any)
	tid, _ := team["id"].(string)
	if status != 201 || tid == "" {
		t.Fatalf("create = %d %v", status, body)
	}
	if again, body := create(); again != 201 || body["tenant"].(map[string]any)["id"] != tid {
		t.Fatalf("replay while a member = %d %v", again, body)
	}
	if _, e := f.sql.Exec(context.Background(), `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'owner')`, tid, heir); e != nil {
		t.Fatal(e)
	}
	if status, body := f.call("DELETE", "/api/v2/tenants/"+tid+"/members/me", cookie, nil); status != 204 {
		t.Fatalf("leave = %d %v", status, body)
	}
	// Only the standard error fields: neither the team nor anything about it in params.
	status, body = create()
	params, _ := body["params"].(map[string]any)
	requestID, _ := body["requestId"].(string)
	if status != 409 || len(body) != 3 || body["code"] != "team_left" || params == nil || len(params) != 0 || requestID == "" {
		t.Fatalf("replay after leaving = %d %v", status, body)
	}
	if f.tenantsOf(cookie) != 0 {
		t.Fatal("the replay created or rejoined a team")
	}
}

func TestSelfServeTeamsCanBeTurnedOff(t *testing.T) {
	f := newInviteFixture(t, server.Options{DisableSelfServeTeams: true})
	if status, body := f.call("GET", "/auth/providers", nil, nil); status != 200 || body["selfServeTeams"] != false {
		t.Fatalf("providers = %d %v", status, body)
	}
	_, cookie := f.outsider("first")
	if status, body := f.call("POST", "/api/v2/tenants", cookie, map[string]string{"name": "研发部"}); status != 403 || body["code"] != "self_serve_teams_disabled" {
		t.Fatalf("create = %d %v", status, body)
	}
	if f.tenantsOf(cookie) != 0 {
		t.Fatal("a team was created while self-serve teams are off")
	}
}

func TestMemberRolesAndLeavingOverHTTP(t *testing.T) {
	f := newInviteFixture(t, server.Options{})
	ownerID, _ := f.store.SessionUser(context.Background(), f.owner.Value)
	members := "/api/v2/tenants/" + f.tenant + "/members/"
	alice, aliceCookie := f.outsider("alice")
	if _, e := f.sql.Exec(context.Background(), `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'member')`, f.tenant, alice); e != nil {
		t.Fatal(e)
	}
	// The only owner can neither step down nor leave.
	if status, body := f.call("PATCH", members+ownerID.ID, f.owner, map[string]string{"role": "member"}); status != 409 || body["code"] != "last_owner" {
		t.Fatalf("demote last owner = %d %v", status, body)
	}
	if status, body := f.call("DELETE", members+"me", f.owner, nil); status != 409 || body["code"] != "last_owner" {
		t.Fatalf("last owner leaves = %d %v", status, body)
	}
	if status, body := f.call("PATCH", members+alice, f.owner, map[string]string{"role": "admin"}); status != 400 || body["code"] != "invalid_role" {
		t.Fatalf("bad role = %d %v", status, body)
	}
	// A member cannot change roles.
	if status, _ := f.call("PATCH", members+alice, aliceCookie, map[string]string{"role": "owner"}); status != 403 {
		t.Fatalf("member promotes = %d", status)
	}
	if status, body := f.call("PATCH", members+alice, f.owner, map[string]string{"role": "owner"}); status != 200 || body["role"] != "owner" {
		t.Fatalf("promote = %d %v", status, body)
	}
	// With a second owner the first may leave; their next request no longer sees the team.
	if status, body := f.call("DELETE", members+"me", f.owner, nil); status != 204 {
		t.Fatalf("leave = %d %v", status, body)
	}
	if f.tenantsOf(f.owner) != 0 {
		t.Fatal("left member still sees the team")
	}
}

func TestOwnerLinkTakeOverOverHTTP(t *testing.T) {
	f := newInviteFixture(t, server.Options{})
	bob, bobCookie := f.outsider("bob")
	if _, e := f.sql.Exec(context.Background(), `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, 'member')`, f.tenant, bob); e != nil {
		t.Fatal(e)
	}
	token, e := f.store.CreateOwnerInvite(context.Background(), f.tenant)
	if e != nil {
		t.Fatal(e)
	}
	// Opening the link only previews it.
	status, preview := f.call("POST", "/api/v1/invites/preview", bobCookie, map[string]string{"token": token})
	if status != 200 || preview["canTakeOver"] != true || preview["alreadyMember"] != true {
		t.Fatalf("preview = %d %v", status, preview)
	}
	var role string
	if e := f.sql.QueryRow(context.Background(), `SELECT role FROM memberships WHERE tenant_id = $1 AND user_id = $2`, f.tenant, bob).Scan(&role); e != nil || role != "member" {
		t.Fatalf("role after preview = %q %v", role, e)
	}
	if status, body := f.call("POST", "/api/v1/invites/accept", bobCookie, map[string]string{"token": token}); status != 200 || body["tenantId"] != f.tenant {
		t.Fatalf("take over = %d %v", status, body)
	}
	_, listed := f.call("GET", "/api/v1/me/tenants", bobCookie, nil)
	if items, _ := listed["items"].([]any); len(items) != 1 || items[0].(map[string]any)["role"] != "owner" {
		t.Fatalf("tenants after take over = %v", listed)
	}
}
