// garth is the control plane: sign-in, projects, sessions, the git
// service and the model gateway, in one binary.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // zone names resolve on a host without /usr/share/zoneinfo

	"github.com/burnspring/garth/internal/auth"
	"github.com/burnspring/garth/internal/bedrock"
	"github.com/burnspring/garth/internal/egress"
	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/openrouter"
	"github.com/burnspring/garth/internal/sandbox"
	"github.com/burnspring/garth/internal/seal"
	"github.com/burnspring/garth/internal/server"
	"github.com/burnspring/garth/internal/store"
	"github.com/burnspring/garth/web"
)

// env reads a setting from the environment. Settings are few on purpose:
// only what Garth needs before its database opens or to reach its
// infrastructure. Everything else is derived, fixed, or an administrator's
// choice kept in the database.
func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// defaultModel seeds Admin → Models on a new install.
const defaultModel = "us.anthropic.claude-haiku-4-5-20251001-v1:0"

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(env(k, "")); err == nil {
		return n
	}
	return def
}

func main() {
	gitsvc.RunHook() // a session's push, checked by the hooks this binary installs
	if len(os.Args) > 1 && os.Args[1] == "version" {
		os.Stdout.WriteString(version + "\n")
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "local-admin" {
		os.Exit(localAdminCmd(os.Args[2:]))
	}
	var (
		dataDir     = flag.String("data", env("GARTH_DATA", ".data"), "state directory: database, repos, cookie key")
		uiAddr      = flag.String("ui", env("GARTH_UI_ADDR", "127.0.0.1:8090"), "browser listener (keep it loopback)")
		podAddr     = flag.String("pod", env("GARTH_POD_ADDR", "10.42.0.1:8091"), "pod-facing listener: git and the model gateway")
		podURL      = flag.String("pod-url", env("GARTH_POD_URL", ""), "how pods reach the pod listener (default http://<pod addr>)")
		kubeconfig  = flag.String("kubeconfig", env("KUBECONFIG", filepath.Join(os.Getenv("HOME"), ".kube", "config")), "kubeconfig")
		namespace   = flag.String("namespace", env("GARTH_NAMESPACE", "garth"), "namespace of the warm pool and claims")
		pool        = flag.String("pool", env("GARTH_POOL", "garth"), "SandboxWarmPool to claim from")
		region      = flag.String("region", env("AWS_REGION", "us-east-1"), "Bedrock region")
		orURL       = flag.String("openrouter-url", env("GARTH_OPENROUTER_URL", openrouter.DefaultURL), "OpenRouter's API (tests)")
		devSignIn   = flag.Bool("dev-sign-in", env("GARTH_DEV_SIGN_IN", "") == "1", "allow the bare-username sign-in (until OIDC is set up); loopback only unless GARTH_DEV_SIGN_IN_ANYWHERE=1")
		devAnywhere = env("GARTH_DEV_SIGN_IN_ANYWHERE", "") == "1"
		kmsKey      = flag.String("kms-key", env("GARTH_KMS_KEY", ""), "AWS KMS key (id, ARN or alias) that wraps the key secrets are sealed with; empty keeps it in the data directory")
		trusted     = flag.String("trusted-proxies", env("GARTH_TRUSTED_PROXIES", ""), "comma-separated address ranges (CIDR) whose X-Forwarded-For/-Proto are believed: the ingress (default loopback)")
		podInFlight = flag.Int("pod-max-in-flight", envInt("GARTH_POD_MAX_IN_FLIGHT", 64), "requests one sandbox address may have in flight on the pod listener, proxy tunnels included (0: no limit)")
		repoMax     = flag.Int64("repo-max-bytes", int64(envInt("GARTH_REPO_MAX_BYTES", 2<<30)), "the most one project's repository may hold before pushes from sandboxes are refused (0: no limit)")
		podBind     = flag.String("pod-bind", env("GARTH_POD_BIND", "log"), "take a session token only from its own pod's address: enforce, log (say so, let it through) or off")
	)
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if *devSignIn && !loopback(*uiAddr) {
		if !devAnywhere {
			fatal("dev sign-in", errors.New("GARTH_DEV_SIGN_IN is on and the UI listener ("+*uiAddr+") is not loopback, so anyone who reaches it could sign in as anyone; set up OIDC, or set GARTH_DEV_SIGN_IN_ANYWHERE=1 to accept that"))
		}
		slog.Warn("development sign-in is on and the UI listener is not loopback: anyone who reaches " + *uiAddr + " can sign in as anyone, administrators included (GARTH_DEV_SIGN_IN_ANYWHERE=1)")
	}
	if !*devSignIn {
		slog.Info("development sign-in is off (GARTH_DEV_SIGN_IN=1 turns it on); people sign in with single sign-on")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		fatal("data dir", err)
	}
	// Owner-only, also when an older Garth made it wider. A volume root
	// the kubelet mounted stays owned by root, so a non-root process can't
	// chmod it: say so and go on (the manifest points GARTH_DATA at a
	// subdirectory Garth creates itself, which this does tighten).
	if err := os.Chmod(*dataDir, 0o700); err != nil {
		if !errors.Is(err, os.ErrPermission) {
			fatal("data dir", err)
		}
		slog.Warn("data dir is not owned by this process, so its mode is left as it is; point GARTH_DATA at a subdirectory to keep it owner-only", "dir", *dataDir, "err", err)
	}
	st, err := store.Open(filepath.Join(*dataDir, "garth.db"))
	if err != nil {
		fatal("store", err)
	}
	defer st.Close()
	var sealer seal.Sealer
	if *kmsKey != "" {
		sealer, err = seal.KMS(ctx, *region, *kmsKey, filepath.Join(*dataDir, "seal.key.kms"))
	} else {
		sealer, err = seal.Local(filepath.Join(*dataDir, "seal.key"))
	}
	if err != nil {
		fatal("seal key", err)
	}
	key, err := cookieKey(filepath.Join(*dataDir, "cookie.key"), sealer)
	if err != nil {
		fatal("cookie key", err)
	}
	git, err := gitsvc.New(filepath.Join(*dataDir, "repos"))
	if err != nil {
		fatal("git", err)
	}
	sb, err := sandbox.New(*kubeconfig, *namespace, *pool)
	if err != nil {
		fatal("sandbox", err)
	}
	if *podURL == "" {
		*podURL = "http://" + *podAddr
	}
	var proxies []*net.IPNet
	for _, c := range splitList(*trusted) {
		if !strings.Contains(c, "/") {
			if ip := net.ParseIP(c); ip != nil && ip.To4() != nil {
				c += "/32"
			} else {
				c += "/128"
			}
		}
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			fatal("GARTH_TRUSTED_PROXIES", err)
		}
		proxies = append(proxies, n)
	}
	au := auth.New(key)
	srv := server.New(server.Config{
		PodURL: *podURL, Model: defaultModel, ShimPort: 7681, StartTimeout: 3 * time.Minute,
		DevSignIn: *devSignIn, PodMaxInFlight: *podInFlight, PodBind: *podBind, IsolationCanary: canary(*uiAddr), RepoMaxBytes: *repoMax, TrustedProxies: proxies, DataDir: *dataDir, OpenRouterURL: *orURL, Version: version, Commit: commit,
	}, st, au, git, sb, nil, web.FS, sealer)
	gw, err := bedrock.NewGateway(ctx, *region, srv.GatewayHooks())
	if err != nil {
		fatal("gateway", err)
	}
	srv.SetGateway(gw)
	// OpenRouter beside Bedrock, with the key an administrator saved on
	// Admin → Models.
	srv.LoadOpenRouterKey(ctx)
	ca, err := egressCA(*dataDir, sealer)
	if err != nil {
		fatal("egress CA", err)
	}
	srv.SetEgress(ca)
	if cat, err := bedrock.NewCatalog(ctx, *region); err == nil {
		srv.SetCatalog(cat)
	} else {
		slog.Warn("model catalog unavailable", "err", err)
	}
	if err := srv.Init(ctx); err != nil {
		fatal("init", err)
	}
	if k, err := srv.InitKey(); err == nil {
		slog.Info("session shims accept only this control plane when their template sets GARTH_INIT_KEY", "GARTH_INIT_KEY", k)
	}

	var bg sync.WaitGroup
	bg.Go(func() { srv.RunReaper(ctx) })
	// No whole-request deadline on either: a push, a model stream, a proxy
	// tunnel and the session socket all run long. Headers and idle
	// keep-alives are bounded.
	ui := &http.Server{Addr: *uiAddr, Handler: srv.UIHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	pod := &http.Server{Addr: *podAddr, Handler: srv.PodHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	errs := make(chan error, 2)
	for _, h := range []*http.Server{ui, pod} {
		go func() {
			if err := h.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errs <- err
			}
		}()
	}
	slog.Info("garth up", "ui", *uiAddr, "pod", *podAddr)
	failed := false
	select {
	case <-ctx.Done():
	case err := <-errs:
		slog.Error("listener", "err", err)
		failed = true
	}
	// Stop the background loops too, not only on a signal.
	stop()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = ui.Shutdown(sctx)
	_ = pod.Shutdown(sctx)
	done := make(chan struct{})
	go func() { bg.Wait(); close(done) }()
	select {
	case <-done:
	case <-sctx.Done():
		slog.Warn("background work still running at shutdown")
	}
	if failed {
		st.Close()
		os.Exit(1)
	}
}

// canary is the UI listener as a pod would reach it, which the network
// policy must not let one do: the pod's own address (POD_IP, or the first
// that isn't loopback) and the UI port. None when the UI is on loopback.
func canary(uiAddr string) string {
	host, port, err := net.SplitHostPort(uiAddr)
	if err != nil || loopback(uiAddr) {
		return ""
	}
	if ip := net.ParseIP(host); host != "" && (ip == nil || !ip.IsUnspecified()) {
		return net.JoinHostPort(host, port)
	}
	if ip := os.Getenv("POD_IP"); ip != "" {
		return net.JoinHostPort(ip, port)
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() && n.IP.To4() != nil {
			return net.JoinHostPort(n.IP.String(), port)
		}
	}
	return ""
}

// loopback says whether a listen address only accepts this machine.
func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// egressCA is the sandbox proxy's CA: its certificate beside the data, its
// key sealed.
func egressCA(dir string, s seal.Sealer) (*egress.CA, error) {
	certPath, keyPath := filepath.Join(dir, "egress-ca.pem"), filepath.Join(dir, "egress-ca.key.sealed")
	if c, err := os.ReadFile(certPath); err == nil {
		k, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, err
		}
		key, err := s.Open(string(k))
		if err != nil {
			return nil, err
		}
		return egress.LoadCA(c, key)
	}
	ca, err := egress.NewCA()
	if err != nil {
		return nil, err
	}
	c, k, err := ca.Marshal()
	if err != nil {
		return nil, err
	}
	sealed, err := s.Seal(k)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, []byte(sealed), 0o600); err != nil {
		return nil, err
	}
	return ca, os.WriteFile(certPath, c, 0o644)
}

// cookieKey is the key sign-in cookies are signed with, kept sealed: with
// the sign-in ids in the database, a copy of the volume would otherwise be
// enough to forge a live sign-in. A key an older Garth left in the clear is
// sealed in place, so nobody is signed out.
func cookieKey(path string, s seal.Sealer) ([]byte, error) {
	const sealedPrefix = "wbs1:"
	b, err := os.ReadFile(path)
	switch {
	case err == nil && strings.HasPrefix(string(b), sealedPrefix):
		key, err := s.Open(strings.TrimSpace(string(b)))
		if err != nil {
			return nil, err
		}
		if len(key) < 32 {
			return nil, errors.New("cookie.key is too short")
		}
		return key, nil
	case err == nil && len(b) >= 32:
		return b, writeSealed(path, b, s)
	case err != nil && !os.IsNotExist(err):
		return nil, err
	}
	b = make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, writeSealed(path, b, s)
}

// writeSealed replaces a file with its content sealed, in one rename.
func writeSealed(path string, b []byte, s seal.Sealer) error {
	sealed, err := s.Seal(b)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(sealed), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func fatal(what string, err error) {
	slog.Error(what, "err", err)
	os.Exit(1)
}
