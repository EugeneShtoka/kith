package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

const sessionsUsage = "usage: kith sessions [list | rename <id> <name> | sign-out <id>...]"

// runSessions is `kith sessions`: the sessions (devices) logged in to the Matrix
// account, as its homeserver lists them (list), naming one as other clients show it
// (rename), or ending old ones, which revokes their access tokens (sign-out).
func runSessions(args []string) error {
	fs := flag.NewFlagSet("sessions", flag.ExitOnError)
	configPath := fs.String("config", "", "path to config file (default: XDG config dir)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse sessions flags: %w", err)
	}
	verb, rest := "", fs.Args()
	if len(rest) > 0 {
		verb, rest = rest[0], rest[1:]
	}
	switch {
	case verb == "" || verb == "list" && len(rest) == 0:
		return withMatrixAccount(*configPath, listSessions)
	case verb == "rename" && len(rest) >= 2:
		return withMatrixAccount(*configPath, func(ctx context.Context, b *daemon.Remote, acc domain.Account) error {
			if err := b.RenameMatrixSession(ctx, acc.On, rest[0], strings.Join(rest[1:], " ")); err != nil {
				return fmt.Errorf("rename session %s: %w", rest[0], err)
			}
			fmt.Printf("Renamed %s.\n", rest[0])
			return nil
		})
	case verb == "sign-out" && len(rest) >= 1:
		// Asked before the call's deadline starts: typing it takes a while.
		password, err := readSecret("Matrix account password")
		if err != nil {
			return err
		}
		return withMatrixAccount(*configPath, func(ctx context.Context, b *daemon.Remote, acc domain.Account) error {
			switch err := b.SignOutMatrixSessions(ctx, acc.On, rest, password); {
			case errors.Is(err, api.ErrBadPassword):
				return errors.New("that account password is not correct")
			case err != nil:
				return fmt.Errorf("sign out %s: %w", strings.Join(rest, ", "), err)
			}
			fmt.Printf("Signed out %s; their access tokens no longer work.\n", strings.Join(rest, ", "))
			return nil
		})
	}
	return errors.New(sessionsUsage)
}

// withMatrixAccount runs do against this config's kithd, on its Matrix account.
func withMatrixAccount(configPath string, do func(context.Context, *daemon.Remote, domain.Account) error) error {
	return withDevices(configPath, func(ctx context.Context, b *daemon.Remote) error {
		acc, err := matrixAccount(ctx, b)
		if err != nil {
			return err
		}
		return do(ctx, b, acc)
	})
}

// listSessions writes the account's sessions, most recently seen first.
func listSessions(ctx context.Context, b *daemon.Remote, acc domain.Account) error {
	sessions, err := b.MatrixSessions(ctx, acc.On)
	if err != nil {
		return fmt.Errorf("list the sessions: %w", err)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	// The tabwriter only buffers: Flush reports a failed write.
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tLAST SEEN\tIP\t")
	for _, s := range sessions {
		seen, this := "never", ""
		if !s.LastSeen.IsZero() {
			seen = s.LastSeen.Local().Format("2006-01-02 15:04")
		}
		if s.Current {
			this = "(kith)"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.ID, s.Name, seen, s.LastSeenIP, this)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("list the sessions: %w", err)
	}
	return nil
}
