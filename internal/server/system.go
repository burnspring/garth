package server

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// ---- system health ----

type healthCheck struct {
	ID     string `json:"id"`
	Group  string `json:"group"`
	Name   string `json:"name"`
	State  string `json:"state"` // ok | warn | fail
	Detail string `json:"detail"`
	TookMs int64  `json:"took_ms"`
}

// ClusterInfo is optional on a Sandbox: what the cluster is.
type ClusterInfo interface {
	Cluster(ctx context.Context) (version string, nodes int, runtimeClasses []string, err error)
}

func timed(group, id, name string, f func() (string, string)) healthCheck {
	start := time.Now()
	state, detail := f()
	return healthCheck{ID: id, Group: group, Name: name, State: state, Detail: detail, TookMs: time.Since(start).Milliseconds()}
}

func diskUsage(path string) (size, used uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	size = st.Blocks * uint64(st.Bsize)
	free := st.Bavail * uint64(st.Bsize)
	return size, size - free, nil
}

func dirSize(root string) int64 {
	var n int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

func (s *Server) checks(ctx context.Context) []healthCheck {
	var out []healthCheck
	out = append(out, timed("Control plane", "db", "Database", func() (string, string) {
		var res string
		if err := s.store.DB().QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&res); err != nil || res != "ok" {
			return "fail", "integrity check: " + firstNonEmpty(res, fmt.Sprint(err))
		}
		return "ok", "SQLite, WAL mode, integrity check passed"
	}))
	out = append(out, timed("Control plane", "seal", "Secrets at rest", func() (string, string) {
		if s.seal.Kind() == "kms" {
			return "ok", "Sealed under KMS key " + s.seal.KeyID()
		}
		if s.publicURL() != "" {
			return "fail", "Sealed with a key file beside the database, so a copy of the data volume opens every secret and the issuer key; set GARTH_KMS_KEY"
		}
		return "warn", "Sealed with a key file in the data directory; set GARTH_KMS_KEY to wrap it with KMS"
	}))
	out = append(out, timed("Control plane", "listener", "Pod listener", func() (string, string) {
		return "ok", s.cfg.PodURL + " — git, the model gateway, Toft, upstream git and the egress proxy"
	}))
	out = append(out, timed("Control plane", "signin", "Sign-in", func() (string, string) {
		o := s.oidcSettings(ctx)
		dev := s.cfg.DevSignIn && s.policies(ctx).SignIn != "oidc"
		switch {
		case dev && s.publicURL() != "":
			return "fail", "Development sign-in is on and Garth has a public address: anyone who reaches the page signs in as anyone. Turn off GARTH_DEV_SIGN_IN"
		case s.devSignInAllowed(&http.Request{}) && o.Enabled:
			return "warn", "Single sign-on is on, and so is the development sign-in: anyone who reaches the page signs in as anyone"
		case s.cfg.DevSignIn && s.policies(ctx).SignIn != "oidc":
			return "warn", "Development sign-in is on: anyone who reaches the page signs in as anyone"
		case o.Enabled:
			return "ok", "Single sign-on with " + o.Issuer
		}
		return "fail", "No way to sign in is turned on"
	}))
	out = append(out, timed("Control plane", "sources", "Trusted sources", func() (string, string) {
		switch sp := s.sourcePolicy(ctx); sp.Mode {
		case "any":
			return "warn", "Any public git repository can become a project; list the hosts and organizations you trust under Admin → Trusted sources"
		case "listed":
			return "ok", fmt.Sprintf("%d trusted source pattern(s)", len(sp.Patterns))
		}
		return "ok", "Importing from git is off"
	}))
	out = append(out, timed("Cluster", "api", "Kubernetes API", func() (string, string) {
		ci, ok := s.sandbox.(ClusterInfo)
		if !ok {
			return "warn", "Not checked"
		}
		v, n, _, err := ci.Cluster(ctx)
		if err != nil {
			return "fail", err.Error()
		}
		return "ok", fmt.Sprintf("Reachable: %s, %d node(s)", v, n)
	}))
	out = append(out, timed("Cluster", "pool", "Warm pool", func() (string, string) {
		ps, ok := s.sandbox.(PoolStatus)
		if !ok {
			return "warn", "Not checked"
		}
		r, ready, err := ps.Pool(ctx)
		if err != nil {
			return "fail", err.Error()
		}
		if ready == 0 && r > 0 {
			return "warn", fmt.Sprintf("0 of %d ready: the next session waits for a pod to start", r)
		}
		return "ok", fmt.Sprintf("%d of %d ready", ready, r)
	}))
	out = append(out, timed("Cluster", "runtime", "Sandbox isolation", func() (string, string) {
		ts, ok := s.sandbox.(TemplateSource)
		if !ok {
			return "warn", "Not checked"
		}
		list, err := ts.Templates(ctx)
		if err != nil || len(list) == 0 {
			return "warn", "Not checked: no template could be read"
		}
		var missing []string
		for _, t := range list {
			var m []string
			if t.Runtime != "gvisor" {
				m = append(m, "gVisor (runtimeClassName: gvisor)")
			}
			if !t.ReadOnlyRoot {
				m = append(m, "a read-only root filesystem")
			}
			if !t.OwnNodes {
				m = append(m, "a node pool of its own (node selector and toleration)")
			}
			if t.HostAccess {
				m = append(m, "no host network, PID, IPC or paths")
			}
			if len(m) > 0 {
				missing = append(missing, t.ID+" lacks "+strings.Join(m, ", "))
			}
		}
		if len(missing) > 0 {
			return "fail", strings.Join(missing, "; ") + ". See deploy/k8s/garth.yaml"
		}
		return "ok", fmt.Sprintf("%d template(s): gVisor, read-only root, own node pool. Instance metadata on those nodes isn't visible from here: keep its hop limit at 1", len(list))
	}))
	out = append(out, timed("Cluster", "netpol", "Network isolation", func() (string, string) {
		if s.cfg.IsolationCanary == "" {
			return "warn", "Not checked: the UI listener is on loopback, so there is nothing for a sandbox to be kept from"
		}
		s.podMu.Lock()
		ok, bad, detail := s.isoOK, s.isoBad, s.isoDetail
		s.podMu.Unlock()
		switch {
		case !bad.IsZero() && bad.After(ok):
			return "fail", "A sandbox reached the UI listener (" + detail + "), which the network policy forbids: the cluster isn't enforcing NetworkPolicy, so nothing keeps sandboxes from each other or from the control plane. Turn on the CNI's policy engine (deploy/k8s/eks-nodegroups.md)"
		case !ok.IsZero():
			return "ok", "A sandbox tried the UI listener " + ok.UTC().Format("2006-01-02 15:04") + " UTC and was kept from it"
		}
		return "warn", "Not checked yet: each session's sandbox tries the UI listener when it starts"
	}))
	out = append(out, timed("Cluster", "initkey", "Sandbox binding", func() (string, string) {
		ts, ok := s.sandbox.(TemplateSource)
		if !ok {
			return "warn", "Not checked"
		}
		list, err := ts.Templates(ctx)
		key, kerr := s.InitKey()
		if err != nil || kerr != nil || len(list) == 0 {
			return "warn", "Not checked: no template could be read"
		}
		var missing []string
		for _, t := range list {
			if t.InitKey != key {
				missing = append(missing, t.ID)
			}
		}
		if len(missing) > 0 {
			return "fail", strings.Join(missing, ", ") + ": the shim takes its session from whoever reaches its port first. Set GARTH_INIT_KEY=" + key + " in the template's environment so it accepts only this control plane"
		}
		bind := map[string]string{"enforce": "a session token works only from its own sandbox", "log": "a session token used from another sandbox is logged, not refused (GARTH_POD_BIND=enforce)"}[s.cfg.PodBind]
		if bind == "" {
			bind = "a session token works from any sandbox (GARTH_POD_BIND=enforce)"
		}
		st := "ok"
		if s.cfg.PodBind != "enforce" {
			st = "warn"
		}
		return st, fmt.Sprintf("%d template(s) accept only this control plane's init; %s", len(list), bind)
	}))
	out = append(out, timed("Model gateway", "models", "Offered models", func() (string, string) {
		ms, _ := s.store.Models(ctx)
		n := 0
		for _, m := range ms {
			if m.Enabled {
				n++
			}
		}
		if n == 0 {
			return "fail", "No model is offered"
		}
		return "ok", fmt.Sprintf("%d offered", n)
	}))
	out = append(out, timed("Model gateway", "bedrock", "Bedrock", func() (string, string) {
		if s.catalog == nil {
			return "warn", "The catalog isn't configured"
		}
		offers, err := s.catalog.Offers(ctx)
		if err != nil {
			return "fail", err.Error()
		}
		granted := 0
		for _, o := range offers {
			if o.Access == "granted" {
				granted++
			}
		}
		return "ok", fmt.Sprintf("%d Anthropic models in the region, %d granted to this account", len(offers), granted)
	}))
	out = append(out, timed("Storage", "disk", "Data disk", func() (string, string) {
		size, used, err := diskUsage(s.cfg.DataDir)
		if err != nil {
			return "fail", err.Error()
		}
		pct := float64(used) * 100 / float64(max(size, 1))
		state := "ok"
		if pct >= 90 {
			state = "fail"
		} else if pct >= 80 {
			state = "warn"
		}
		return state, fmt.Sprintf("%.0f%% used of %.1f GB", pct, float64(size)/1e9)
	}))
	n := s.notifySettings(ctx)
	out = append(out, timed("Integrations", "smtp", "Email", func() (string, string) {
		switch {
		case !n.Email.Enabled:
			return "warn", "Off: alerts and approvals are in the app only"
		case n.Email.LastTest != nil && !n.Email.LastTest.OK:
			return "fail", n.Email.LastTest.Message
		}
		return "ok", n.Email.Host
	}))
	out = append(out, timed("Integrations", "slack", "Slack", func() (string, string) {
		switch {
		case !n.Slack.Enabled:
			return "warn", "Off"
		case n.Slack.LastTest != nil && !n.Slack.LastTest.OK:
			return "fail", n.Slack.LastTest.Message
		}
		return "ok", "Posts to " + n.Slack.DefaultChannel
	}))
	for _, h := range s.gitHosts(ctx) {
		if !h.Enabled {
			continue
		}
		out = append(out, timed("Integrations", "git-"+h.ID, h.Name, func() (string, string) {
			if h.ClientID == "" || !h.SecretSet {
				return "fail", "Enabled, but no client id and secret: nobody can connect"
			}
			return "ok", fmt.Sprintf("%d people connected", h.PeopleConnected)
		}))
	}
	return out
}

func (s *Server) systemInfo(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	host, _ := os.Hostname()
	dbPath := filepath.Join(s.cfg.DataDir, "garth.db")
	var dbSize int64
	if fi, err := os.Stat(dbPath); err == nil {
		dbSize = fi.Size()
	}
	var users, projects, sessions int
	db := s.store.DB()
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&users)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects`).Scan(&projects)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&sessions)
	cluster := map[string]any{"name": "", "version": "", "nodes": 0, "agent_sandbox": "", "runtime_classes": []string{}}
	if ci, ok := s.sandbox.(ClusterInfo); ok {
		if v, n, rc, err := ci.Cluster(ctx); err == nil {
			cluster = map[string]any{"name": "kubernetes", "version": v, "nodes": n, "agent_sandbox": "v1.0.10", "runtime_classes": nonNilStrings(rc)}
		}
	}
	image := ""
	for _, t := range s.templateList(ctx) {
		if t.IsDefault {
			image = t.Image
		}
	}
	key := map[string]string{"kind": s.seal.Kind()}
	if id := s.seal.KeyID(); id != "" {
		key["id"] = id
	}
	built := ""
	if fi, err := os.Stat(os.Args[0]); err == nil {
		built = fi.ModTime().UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": s.cfg.Version, "commit": s.cfg.Commit, "built_at": built, "started_at": s.started,
		"go": runtime.Version(), "host": host, "data_dir": s.cfg.DataDir, "credential_key": key,
		"database":   map[string]any{"path": dbPath, "size": dbSize, "users": users, "projects": projects, "sessions": sessions},
		"cluster":    cluster,
		"components": []map[string]string{{"name": "Pi", "version": piVersion, "note": "pinned in the session image"}, {"name": "Session image", "version": firstNonEmpty(image, "garth-session:0.4.0")}},
		"checked_at": time.Now(), "checks": s.checks(ctx),
	})
}

// ---- storage ----

func (s *Server) storageReport(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	l := s.labels(ctx)
	type disk struct {
		Mount  string   `json:"mount"`
		Label  string   `json:"label"`
		SizeGB float64  `json:"size_gb"`
		UsedGB float64  `json:"used_gb"`
		Holds  []string `json:"holds"`
	}
	disks := []disk{}
	abs, _ := filepath.Abs(s.cfg.DataDir)
	if size, used, err := diskUsage(abs); err == nil {
		disks = append(disks, disk{abs, "Control plane data", float64(size) / 1e9, float64(used) / 1e9, []string{"repos (project repositories, work in progress)", "garth.db"}})
	}
	if size, used, err := diskUsage("/"); err == nil && !sameDevice(abs, "/") {
		disks = append(disks, disk{"/", "Node root", float64(size) / 1e9, float64(used) / 1e9, []string{"images and session workspaces (k3s)"}})
	}
	type workspace struct {
		SessionID    string    `json:"session_id"`
		Username     string    `json:"username"`
		Project      string    `json:"project"`
		Node         string    `json:"node"`
		UsedGB       float64   `json:"used_gb"`
		LastSaved    string    `json:"last_saved,omitempty"`
		LastActivity time.Time `json:"last_activity"`
	}
	type snapshot struct {
		SessionID string    `json:"session_id"`
		Username  string    `json:"username"`
		Project   string    `json:"project"`
		SizeGB    float64   `json:"size_gb"`
		PausedAt  time.Time `json:"paused_at"`
	}
	workspaces, snapshots := []workspace{}, []snapshot{}
	xs, _ := s.store.SessionsInStates(ctx, store.SessionRunning, store.SessionPaused)
	info, _ := s.sandbox.(PodInfo)
	for _, x := range xs {
		saved := ""
		if t, ok := s.git.HasWIP(ctx, x.ProjectID, x.ID); ok {
			saved = t.UTC().Format(time.RFC3339)
		}
		if x.State == store.SessionPaused {
			at := x.LastActivity
			if x.PausedAt != nil {
				at = *x.PausedAt
			}
			snapshots = append(snapshots, snapshot{x.ID, x.Username, l.of("project", x.ProjectID), 0, at})
			continue
		}
		node := "—"
		if info != nil {
			if _, n, _, _, err := info.PodInfo(ctx, x.Claim); err == nil {
				node = n
			}
		}
		workspaces = append(workspaces, workspace{x.ID, x.Username, l.of("project", x.ProjectID), node, 0, saved, x.LastActivity})
	}
	type repo struct {
		Project   string  `json:"project"`
		ProjectID string  `json:"project_id"`
		SizeMB    float64 `json:"size_mb"`
		Branches  int     `json:"branches"`
	}
	repos := []repo{}
	var total int64
	ps, _ := s.store.AllProjects(ctx)
	for _, p := range ps {
		n := dirSize(filepath.Join(s.git.Root, p.ID+".git"))
		total += n
		bs, _ := s.git.Branches(ctx, p.ID, p.DefaultBranch)
		repos = append(repos, repo{p.Name, p.ID, float64(n) / 1e6, len(bs)})
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].SizeMB > repos[j].SizeMB })
	writeJSON(w, http.StatusOK, map[string]any{
		"disks": disks, "workspaces": workspaces, "snapshots": snapshots,
		// Paused work lives in the project repositories' WIP refs.
		"snapshot_store": map[string]any{"bucket": "project repositories (WIP refs)", "total_gb": float64(total) / 1e9, "monthly_cost": 0},
		"repos":          repos, "images": []any{}, "warn_at": 80, "danger_at": 90,
	})
}

// piVersion is the Pi the session image pins (sandbox/Dockerfile).
const piVersion = "1.5.2"

// ---- the sandbox, for administrators ----

func (s *Server) sandboxInfo(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	var def templateOut
	for _, t := range s.templateList(ctx) {
		if t.IsDefault {
			def = t
		}
	}
	eg := s.egressPolicy(ctx)
	egress := []string{"The control plane's pod listener: git, the model gateway, Toft, upstream git, the proxy", "DNS"}
	if eg.Mode == "internet" {
		egress = append(egress, "The public internet, through the egress proxy")
	} else {
		egress = append(egress, fmt.Sprintf("%d listed destinations, through the egress proxy", len(eg.Destinations)))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"image": def.Image, "pi_version": piVersion, "toft_version": "0.9.14",
		"warm_pool": def.Warm, "warm_ready": def.WarmReady,
		"cpu_limit": def.CPU, "mem_limit": def.Memory, "disk": def.Disk,
		"runtime_class": firstNonEmpty(def.Runtime, "runc (default)"),
		"egress":        egress,
		"blocked":       []string{"Instance metadata (169.254.169.254)", "The VPC and every private range", "The Kubernetes API", "Other sandboxes"},
	})
}

// sameDevice says whether two paths are on one filesystem.
func sameDevice(a, b string) bool {
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	if err1 != nil || err2 != nil {
		return false
	}
	sa, ok1 := fa.Sys().(*syscall.Stat_t)
	sb, ok2 := fb.Sys().(*syscall.Stat_t)
	return ok1 && ok2 && sa.Dev == sb.Dev
}
