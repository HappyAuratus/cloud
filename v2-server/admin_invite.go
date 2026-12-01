//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wanglongan587/cloud/v2-server/internal/store"
)

// adminInvite is `v2-server admin-invite`: it writes one owner invitation link straight into the
// database and prints it, without starting the server (A6 D4). Whoever can run it on the Cloud
// machine can already change the database and configuration, so it widens nobody's access. With
// self-serve teams the first owner of a deployment usually creates a team instead, so the command
// is mostly for recovery: a team whose owners have all left or been disabled gets a link, and a
// member who confirms it takes over (self-serve teams D4). With V2_SELF_SERVE_TEAMS=false it is
// still how a deployment gets its first team.
//
// Team names repeat, so a team is named by id (-team-id). -list prints every team with its id and
// active owner count. -team names a team by name, accepted only when exactly one team has that
// name; when none has it, the team is created.
func adminInvite(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("admin-invite", flag.ContinueOnError)
	fs.SetOutput(out)
	dbURL := fs.String("db", envOr("V2_DATABASE_URL", defaultDatabase), "PostgreSQL URL")
	team := fs.String("team", "", "workspace name; created when no workspace has it, refused when several do")
	teamID := fs.String("team-id", "", "workspace id, as -list prints it")
	list := fs.Bool("list", false, "list every workspace with its id and active owner count, then exit")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("admin-invite takes no arguments, got %q", fs.Args())
	}
	// A blank name or id given on purpose (a typo, an unset shell variable) must not fall back to
	// "the only team".
	var blank string
	fs.Visit(func(f *flag.Flag) {
		if (f.Name == "team" || f.Name == "team-id") && strings.TrimSpace(f.Value.String()) == "" {
			blank = f.Name
		}
	})
	if blank != "" {
		return fmt.Errorf("-%s is blank", blank)
	}
	if *team != "" && *teamID != "" {
		return errors.New("give -team or -team-id, not both")
	}
	// Its first run fixes the database's profile, so V2_LOGIN must be the server's (required, as
	// for a server start).
	methods, e := parseLogin(os.Getenv("V2_LOGIN"), false)
	if e != nil {
		return e
	}
	publicURL, e := parsePublicURL(os.Getenv("V2_PUBLIC_URL"))
	if e != nil {
		return e
	}
	ctx := context.Background()
	db, e := store.Open(ctx, *dbURL)
	if e != nil {
		return e
	}
	defer db.Close()
	// Run before the first server start, this is what fixes the database's profile.
	if e := db.ClaimProfile(ctx, databaseProfile(methods)); e != nil {
		return e
	}
	tenants, e := db.AdminTenants(ctx)
	if e != nil {
		return e
	}
	if *list {
		if len(tenants) == 0 {
			fmt.Fprintln(out, "No workspace exists yet.")
		}
		for _, t := range tenants {
			fmt.Fprintf(out, "%s\t%q\towners=%d\tstatus=%s\n", t.ID, t.Name, t.Owners, t.Status)
		}
		return nil
	}
	target, name, e := pickTeam(tenants, strings.TrimSpace(*team), strings.TrimSpace(*teamID))
	if e != nil {
		return e
	}
	var token string
	if target == "" {
		if name, e = store.NormalizeTeamName(name); e != nil {
			return fmt.Errorf("-team: %w", e)
		}
		_, token, e = db.CreateTenantWithOwnerInvite(ctx, name)
	} else {
		token, e = db.CreateOwnerInvite(ctx, target)
	}
	if e != nil {
		return e
	}
	link := "/invite/" + token
	if publicURL != nil {
		link = publicURL.String() + link
	}
	fmt.Fprintf(out, "Owner invitation for %q, usable once within %s:\n%s\n", name, store.OwnerInviteTTL, link)
	if publicURL == nil {
		fmt.Fprintln(out, "V2_PUBLIC_URL is not set: open the path above on the address browsers use for this server.")
	}
	return nil
}

// pickTeam resolves the flags to a team id and its name; an empty id with a name means "create it".
func pickTeam(tenants []store.AdminTenant, name, id string) (string, string, error) {
	switch {
	case id != "":
		for _, t := range tenants {
			if t.ID == id {
				return t.ID, t.Name, nil
			}
		}
		return "", "", fmt.Errorf("no workspace has id %s; see -list", id)
	case name != "":
		var found []store.AdminTenant
		for _, t := range tenants {
			if t.Name == name {
				found = append(found, t)
			}
		}
		switch len(found) {
		case 0:
			return "", name, nil
		case 1:
			return found[0].ID, found[0].Name, nil
		}
		return "", "", fmt.Errorf("several workspaces are named %q (%s); pick one with -team-id", name, describe(found))
	}
	switch len(tenants) {
	case 0:
		return "", "", errors.New("no workspace exists yet; name the one to create with -team")
	case 1:
		return tenants[0].ID, tenants[0].Name, nil
	}
	return "", "", fmt.Errorf("several workspaces exist (%s); pick one with -team-id", describe(tenants))
}

func describe(tenants []store.AdminTenant) string {
	parts := make([]string, len(tenants))
	for i, t := range tenants {
		parts[i] = fmt.Sprintf("%s %q", t.ID, t.Name)
	}
	return strings.Join(parts, ", ")
}
