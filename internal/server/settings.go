package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// Policies are the organization's rules for sessions, spend and sign-in.
type Policies struct {
	DefaultUserBudget      *float64 `json:"default_user_budget,omitempty"`
	DefaultUserDailyBudget *float64 `json:"default_user_daily_budget,omitempty"`
	OrgBudget              *float64 `json:"org_budget,omitempty"`
	OrgDailyBudget         *float64 `json:"org_daily_budget,omitempty"`
	OnBudgetExceeded       string   `json:"on_budget_exceeded"` // warn | block
	SessionIdleMinutes     int      `json:"session_idle_minutes"`
	SessionMaxHours        int      `json:"session_max_hours"`
	MaxSessionsPerUser     int      `json:"max_sessions_per_user"`
	AllowPrivateProjects   bool     `json:"allow_private_projects"`
	AllowImports           bool     `json:"allow_imports"`
	PackageInstalls        string   `json:"package_installs"` // off | mirrors | public
	Mirrors                []Mirror `json:"mirrors"`
	AllowTerminal          bool     `json:"allow_terminal"`
	GroupCreation          string   `json:"group_creation"` // everyone | admins
	SignIn                 string   `json:"sign_in"`        // dev | oidc
	// WarmSandboxes is how many idle sandboxes the warm pool keeps; nil
	// leaves the pool at the size it was deployed with.
	WarmSandboxes *int `json:"warm_sandboxes,omitempty"`
	// DisplayTimeZone is the zone times are shown in for whoever hasn't
	// chosen one; empty is each person's browser.
	DisplayTimeZone string `json:"display_time_zone"`
	// InstallName is what this install calls itself in its email and Slack
	// messages, as Toft's install name. Empty is "Garth".
	InstallName string `json:"install_name"`
}

// normalizeTimeZone checks a zone name: "" (no choice), "UTC" or an IANA
// name. A person may also choose "browser"; an install default may not.
func normalizeTimeZone(raw string, person bool) (string, error) {
	v := strings.TrimSpace(raw)
	switch {
	case v == "":
		return "", nil
	case strings.EqualFold(v, "utc"), strings.EqualFold(v, "etc/utc"):
		return "UTC", nil
	case person && strings.EqualFold(v, "browser"):
		return "browser", nil
	case strings.EqualFold(v, "local"):
		return "", errors.New(`"Local" is the server's zone; name one such as Europe/London`)
	}
	if _, err := time.LoadLocation(v); err != nil {
		return "", fmt.Errorf("%q is not a time zone; name one such as America/New_York or UTC", v)
	}
	return v, nil
}

type Mirror struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

func defaultPolicies(devSignIn bool) Policies {
	signIn := "oidc"
	if devSignIn {
		signIn = "dev"
	}
	return Policies{
		OnBudgetExceeded: "warn", SessionIdleMinutes: 60, SessionMaxHours: 12, MaxSessionsPerUser: 3,
		AllowPrivateProjects: true, AllowImports: true, PackageInstalls: "off", Mirrors: []Mirror{},
		AllowTerminal: true, GroupCreation: "everyone", SignIn: signIn,
	}
}

func (s *Server) policies(ctx context.Context) Policies {
	p := defaultPolicies(s.cfg.DevSignIn)
	if err := s.store.GetSetting(ctx, "policies", &p); err != nil {
		slog.Error("policies", "err", err)
	}
	if p.Mirrors == nil {
		p.Mirrors = []Mirror{}
	}
	return p
}

// getPolicies is readable by everyone signed in: pages decide what to offer
// (a terminal, a private project) from it, and nothing in it is secret.
func (s *Server) getPolicies(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.policies(r.Context()))
}
