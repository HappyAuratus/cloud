package server

import (
	"errors"
	"net/http"

	"github.com/wanglongan587/cloud/v2-server/internal/store"
)

// These routes are outside Cloud's contract (see README): Cloud's POST /api/v1/tenants takes a
// globally unique slug and creates a space by it, while v2 team names repeat and a new team gets
// the same default space admin-invite gives (self-serve teams D1, D6, D7).

// createTeam lets any signed-in user create a team and become its owner. It needs no membership:
// no team exists yet to check. V2_SELF_SERVE_TEAMS=false closes it. An Idempotency-Key header
// makes a retry return the team the first request created, or 409 team_left once the user is no
// longer in it.
func (h *handler) createTeam(w http.ResponseWriter, r *http.Request, u store.User) {
	if h.opts.DisableSelfServeTeams {
		fault(w, http.StatusForbidden, "self_serve_teams_disabled")
		return
	}
	if !h.sameOrigin(r) {
		fault(w, http.StatusForbidden, "origin_mismatch")
		return
	}
	name, ok := teamName(w, r)
	if !ok {
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if len(key) > 200 {
		fault(w, http.StatusBadRequest, "invalid_idempotency_key")
		return
	}
	t, e := h.store.CreateTeam(r.Context(), u.ID, name, key)
	switch {
	case errors.Is(e, store.ErrKeyReused):
		fault(w, http.StatusConflict, "idempotency_conflict")
	case errors.Is(e, store.ErrTeamLeft):
		fault(w, http.StatusConflict, "team_left")
	case e != nil:
		internal(w, "create team", e)
	default:
		writeJSON(w, http.StatusCreated, map[string]any{"tenant": t})
	}
}

// renameTeam changes the team's display name; owners only.
func (h *handler) renameTeam(w http.ResponseWriter, r *http.Request, a access) {
	name, ok := teamName(w, r)
	if !ok {
		return
	}
	switch e := h.store.RenameTenant(r.Context(), a.TenantID, name); {
	case errors.Is(e, store.ErrNotFound):
		fault(w, http.StatusNotFound, "not_found")
	case e != nil:
		internal(w, "rename team", e)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"id": a.TenantID, "name": name})
	}
}

// teamName reads {"name"} and normalizes it, answering 400 invalid_name when it is blank or too long.
func teamName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		Name string `json:"name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if !decodeStrict(w, r, &in) {
		return "", false
	}
	name, e := store.NormalizeTeamName(in.Name)
	if e != nil {
		fault(w, http.StatusBadRequest, "invalid_name")
		return "", false
	}
	return name, true
}

// setMemberRole makes a member an owner or an owner a member. The team always keeps one owner, so
// demoting the last one is 409 last_owner.
func (h *handler) setMemberRole(w http.ResponseWriter, r *http.Request, a access) {
	uid := r.PathValue("uid")
	if !squadUUID.MatchString(uid) {
		fault(w, http.StatusNotFound, "member_not_found")
		return
	}
	var in struct {
		Role string `json:"role"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if !decodeStrict(w, r, &in) {
		return
	}
	if in.Role != store.RoleOwner && in.Role != store.RoleMember {
		fault(w, http.StatusBadRequest, "invalid_role")
		return
	}
	switch e := h.store.SetMemberRole(r.Context(), a.TenantID, uid, in.Role); {
	case errors.Is(e, store.ErrNotFound):
		fault(w, http.StatusNotFound, "member_not_found")
	case errors.Is(e, store.ErrLastOwner):
		fault(w, http.StatusConflict, "last_owner")
	case e != nil:
		internal(w, "set member role", e)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"userId": uid, "role": in.Role})
	}
}

// leaveTeam ends the caller's own membership, like an owner removing them: squad memberships end,
// history stays, and the account still signs in. The last active owner must hand over first, and a
// team with no active owner keeps its members until admin-invite recovers it.
func (h *handler) leaveTeam(w http.ResponseWriter, r *http.Request, a access) {
	switch e := h.store.RemoveMember(r.Context(), a.TenantID, a.UserID); {
	case errors.Is(e, store.ErrNotFound):
		// Removed by an owner while leaving: the caller is out either way.
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(e, store.ErrLastOwner):
		fault(w, http.StatusConflict, "last_owner")
	case e != nil:
		internal(w, "leave team", e)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
