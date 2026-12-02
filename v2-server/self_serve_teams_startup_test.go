package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/wanglongan587/cloud/v2-server/internal/server"
	"github.com/wanglongan587/cloud/v2-server/internal/store"
)

// Core cases 1 and 2: a deployment that signs in through huawei-idaas offers self-serve teams
// unless V2_SELF_SERVE_TEAMS=false, and the setting reaches both /auth/providers and the create
// route through the real startup wiring.
func TestSelfServeTeamsFollowTheEnvironmentUnderIDaaS(t *testing.T) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	for _, tc := range []struct {
		value  string
		offers bool
	}{{"", true}, {"true", true}, {"false", false}} {
		t.Run("V2_SELF_SERVE_TEAMS="+tc.value, func(t *testing.T) {
			ctx := t.Context()
			admin, err := pgx.Connect(ctx, base)
			if err != nil {
				t.Fatal(err)
			}
			defer admin.Close(ctx)
			schema := fmt.Sprintf("boot_teams_%d", time.Now().UnixNano())
			if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
				t.Fatal(err)
			}
			defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
			dsn := withSearchPath(t, base, schema+",public")

			const publicURL = "http://127.0.0.1:18080"
			t.Setenv("V2_DATA_DIR", t.TempDir())
			t.Setenv("V2_LOGIN", server.LoginProviderHuaweiIDaaS)
			t.Setenv("V2_PUBLIC_URL", publicURL)
			t.Setenv("V2_IDAAS_CLIENT_ID", "client")
			t.Setenv("V2_IDAAS_CLIENT_SECRET", "secret")
			t.Setenv("V2_USERS_FILE", "")
			t.Setenv("V2_NODE_ASSETS_DIR", "")
			t.Setenv("V2_FRONTEND_DIR", "")
			t.Setenv("V2_PLUGIN_MARKETPLACE_URL", "")
			t.Setenv("V2_SELF_SERVE_TEAMS", tc.value)

			served := errors.New("checked the served handler")
			err = runWithListener("127.0.0.1:0", dsn, false, false, false, func(srv *http.Server) error {
				get := httptest.NewRecorder()
				srv.Handler.ServeHTTP(get, httptest.NewRequest("GET", "/auth/providers", nil))
				if want := fmt.Sprintf(`"selfServeTeams":%v`, tc.offers); !strings.Contains(get.Body.String(), want) {
					return fmt.Errorf("providers = %d %s, want %s", get.Code, get.Body, want)
				}
				db, err := store.Open(ctx, dsn)
				if err != nil {
					return err
				}
				defer db.Close()
				var user string
				if _, err := admin.Exec(ctx, "SET search_path TO "+schema); err != nil {
					return err
				}
				if err := admin.QueryRow(ctx, `INSERT INTO users (source, subject, display_name) VALUES ('test', 'first', '首位员工') RETURNING id`).Scan(&user); err != nil {
					return err
				}
				token, err := db.StartSession(ctx, user, time.Hour)
				if err != nil {
					return err
				}
				post := httptest.NewRequest("POST", "/api/v2/tenants", strings.NewReader(`{"name":"研发部"}`))
				post.Header.Set("Content-Type", "application/json")
				post.Header.Set("Origin", publicURL)
				post.AddCookie(&http.Cookie{Name: server.SessionCookie, Value: token})
				created := httptest.NewRecorder()
				srv.Handler.ServeHTTP(created, post)
				if want := map[bool]int{true: 201, false: 403}[tc.offers]; created.Code != want {
					return fmt.Errorf("create = %d %s, want %d", created.Code, created.Body, want)
				}
				return served
			})
			if !errors.Is(err, served) {
				t.Fatalf("start: %v", err)
			}
		})
	}
}
