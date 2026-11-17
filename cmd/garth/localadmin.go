package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/password"
	"github.com/burnspring/garth/internal/store"
)

const localAdminUsage = `usage: garth local-admin status | enable [--password X | --password-stdin] | disable

The local administrator ("admin") signs in to Garth with a password instead of
the identity provider. This command, run on the machine Garth's data directory
is on, is the only way to turn it on or set its password: nothing retrieves a
password, the hash is all that is kept. "enable" with no password generates
one and prints it once; each enable replaces the password and ends the
account's earlier sign-ins. "disable" forgets the password.

The data directory is GARTH_DATA (default .data), or --data.`

// localAdminCmd is `garth local-admin …`. It talks to the database directly
// (SQLite, alongside a running Garth), never to the server.
func localAdminCmd(args []string) int {
	fs := flag.NewFlagSet("local-admin", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprintln(os.Stderr, localAdminUsage) }
	dataDir := fs.String("data", env("GARTH_DATA", ".data"), "state directory")
	pw := fs.String("password", "", "the password to set (default: generate one)")
	stdin := fs.Bool("password-stdin", false, "read the password from standard input")
	if len(args) == 0 {
		fs.Usage()
		return 2
	}
	verb := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	path := filepath.Join(*dataDir, "garth.db")
	if _, err := os.Stat(path); err != nil {
		fmt.Fprintf(os.Stderr, "garth local-admin: no database at %s (set GARTH_DATA or --data)\n", path)
		return 1
	}
	st, err := store.Open(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "garth local-admin:", err)
		return 1
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch verb {
	case "status":
		a, err := st.LocalAdminState(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "garth local-admin:", err)
			return 1
		}
		switch {
		case !a.Enabled:
			fmt.Println("local administrator: off")
		case time.Now().Before(a.LockedUntil):
			fmt.Printf("local administrator: on (username %s), locked until %s after too many wrong passwords\n", store.LocalAdminName, a.LockedUntil.Format(time.RFC3339))
		default:
			fmt.Printf("local administrator: on (username %s), password set %s\n", store.LocalAdminName, a.UpdatedAt.Format(time.RFC3339))
		}
		return 0
	case "enable":
		p := *pw
		if *stdin {
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				fmt.Fprintln(os.Stderr, "garth local-admin:", err)
				return 1
			}
			p = strings.TrimRight(line, "\r\n")
		}
		generated := p == ""
		if generated {
			p = password.Generate()
		}
		if err := password.Check(p); err != nil {
			fmt.Fprintln(os.Stderr, "garth local-admin:", err)
			return 1
		}
		h, err := password.Hash(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "garth local-admin:", err)
			return 1
		}
		if _, err := st.EnableLocalAdmin(ctx, h); err != nil {
			fmt.Fprintln(os.Stderr, "garth local-admin:", err)
			return 1
		}
		_ = st.Audit(ctx, "garth local-admin", "local_admin.enable", store.LocalAdminName, "password set from the machine")
		if generated {
			fmt.Printf("local administrator on. Sign in as %s with this password (shown once):\n%s\n", store.LocalAdminName, p)
		} else {
			fmt.Printf("local administrator on. Sign in as %s with the password you gave.\n", store.LocalAdminName)
		}
		return 0
	case "disable":
		if err := st.DisableLocalAdmin(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "garth local-admin:", err)
			return 1
		}
		_ = st.Audit(ctx, "garth local-admin", "local_admin.disable", store.LocalAdminName, "")
		fmt.Println("local administrator off; its sign-ins are ended")
		return 0
	default:
		fs.Usage()
		return 2
	}
}
