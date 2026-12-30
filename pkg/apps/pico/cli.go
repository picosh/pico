package pico

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/pssh"
	"github.com/picosh/pico/pkg/shared"

	pipeLogger "github.com/picosh/utils/pipe/log"
)

func getUser(s *pssh.SSHServerConnSession, dbpool db.DB) (*db.User, error) {
	if s.PublicKey() == nil {
		return nil, fmt.Errorf("key not found")
	}

	user := pssh.GetUser(s)
	if user == nil {
		if perms := s.Permissions(); perms != nil {
			if userID := perms.Extensions["user_id"]; userID != "" {
				var err error
				user, err = dbpool.FindUser(userID)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	if user == nil {
		key := shared.KeyForKeyText(s.PublicKey())
		var err error
		user, err = dbpool.FindUserByKey(s.User(), key)
		if err != nil {
			return nil, err
		}
	}

	if user.Name == "" {
		return nil, fmt.Errorf("must have username set")
	}

	return user, nil
}

type Cmd struct {
	User       *db.User
	SshSession *pssh.SSHServerConnSession
	Session    shared.CmdSession
	Log        *slog.Logger
	Dbpool     db.DB
	Write      bool
	// Scopes are the connection's. Certs with scopes can't log in to pico.
	Scopes shared.Scopes

	// DomainTargets are the hosts dns-check expects a custom domain to point at.
	DomainTargets []string

	lookupTXT  func(host, space string) ([]string, error)
	lookupHost func(host string) (cname string, addrs []string, err error)
}

func (c *Cmd) output(out string) {
	_, _ = c.Session.Write([]byte(out + "\r\n"))
}

func (c *Cmd) help() {
	helpStr := "Commands: [help, user, logs, access-logs, notifications, certs, chat, not-found, dns-check, invite]\n"
	helpStr += "help - this message\n"
	helpStr += "user - display user information (returns name, id, account created, pico+ expiration)\n"
	helpStr += "logs - stream user logs\n"
	helpStr += "access-logs - fetch access logs from the last 30 days\n"
	helpStr += "notifications - display user notifications feed\n"
	helpStr += "certs - list, revoke and unrevoke ssh certificates ([revoked | revoke | unrevoke])\n"
	helpStr += "chat - IRC chat (must enable pty with `-t` to the SSH command)\n"
	helpStr += "not-found - return all status 404 requests for a host (hostname.com [year|month])\n"
	helpStr += "dns-check - check a domain's CNAME/A and TXT records for pgs, prose, tuns and picd custom domains (hostname.com or *.hostname.com)\n"
	helpStr += "invite - invite a user to pico (<username> [--write])\n"
	c.output(helpStr)
}

func (c *Cmd) user() {
	plus := ""
	ff, _ := c.Dbpool.FindFeature(c.User.ID, "plus")
	if ff != nil {
		plus = ff.ExpiresAt.Format(time.RFC3339)
	}
	helpStr := fmt.Sprintf(
		"%s\n%s\n%s\n%s",
		c.User.Name,
		c.User.ID,
		c.User.CreatedAt.Format(time.RFC3339),
		plus,
	)
	c.output(helpStr)
}

func (c *Cmd) notFound(host, interval string) error {
	origin := shared.StartOfYear()
	if interval == "month" {
		origin = shared.StartOfMonth()
	}
	c.output(fmt.Sprintf("starting from: %s\n", origin.Format(time.RFC3339)))
	urls, err := c.Dbpool.VisitUrlNotFound(&db.SummaryOpts{
		Host:   host,
		UserID: c.User.ID,
		Limit:  100,
		Origin: origin,
	})
	if err != nil {
		return err
	}
	for _, url := range urls {
		c.output(fmt.Sprintf("%d %s", url.Count, url.Url))
	}
	return nil
}

func (c *Cmd) notifications() error {
	feed, err := shared.UserFeed(c.Dbpool, c.User, "")
	if err != nil {
		return err
	}
	if len(feed.Items) == 0 {
		c.output("no notifications")
		return nil
	}
	c.output(strings.ReplaceAll(shared.FormatFeedText(feed), "\n", "\r\n"))
	return nil
}

func (c *Cmd) accessLogs(_ context.Context) error {
	fromDate := time.Now().AddDate(0, 0, -30)
	logs, err := c.Dbpool.FindAccessLogs(c.User.ID, &fromDate)
	if err != nil {
		return err
	}

	for _, log := range logs {
		jsonData, err := json.Marshal(log)
		if err != nil {
			c.Log.Error("json marshal", "err", err)
			continue
		}
		c.output(string(jsonData))
	}
	return nil
}

func (c *Cmd) logs(ctx context.Context) error {
	conn := shared.NewPicoPipeClient()
	stdoutPipe, err := pipeLogger.ReadLogs(ctx, slog.New(slog.DiscardHandler), conn)

	if err != nil {
		return err
	}

	logChan := make(chan string)
	defer close(logChan)

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case log, ok := <-logChan:
				if log == "" {
					continue
				}
				if !ok {
					return
				}
				_, _ = fmt.Fprintln(c.SshSession, log)
			}
		}
	}()

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 32*1024), 32*1024)
	logger := c.Log.With("hidden", true)
	for scanner.Scan() {
		line := scanner.Text()
		parsedData := map[string]any{}

		err := json.Unmarshal([]byte(line), &parsedData)
		if err != nil {
			logger.Error("json unmarshal", "err", err)
			continue
		}

		if shared.LogVisibleTo(parsedData, c.User) {
			select {
			case logChan <- line:
			case <-ctx.Done():
				return nil
			default:
				logger.Error("log channel is full, dropping log")
				continue
			}
		}
	}
	return scanner.Err()
}

type CliHandler struct {
	DBPool        db.DB
	Logger        *slog.Logger
	DomainTargets []string
}

func Middleware(handler *CliHandler) pssh.SSHServerMiddleware {
	dbpool := handler.DBPool

	return func(next pssh.SSHServerHandler) pssh.SSHServerHandler {
		return func(sesh *pssh.SSHServerConnSession) error {
			args := sesh.Command()
			if len(args) == 0 {
				// Without a pty there is no TUI, and the upload middleware would wait on stdin.
				if _, _, ok := sesh.Pty(); !ok {
					opts := Cmd{Session: sesh}
					opts.help()
					return nil
				}
				return next(sesh)
			}

			user, err := getUser(sesh, dbpool)
			if err != nil {
				_, _ = fmt.Fprintf(sesh.Stderr(), "detected ssh command: %s\n", args)
				s := fmt.Errorf("ERROR: you need to create an account before using the remote cli: %w", err)
				sesh.Fatal(s)
				return s
			}

			if len(args) > 0 && args[0] == "chat" {
				_, _, hasPty := sesh.Pty()
				if !hasPty {
					err := fmt.Errorf(
						"in order to render chat you need to enable PTY with the `ssh -t` flag",
					)

					sesh.Fatal(err)
					return err
				}

				if !db.HasFeature(dbpool, user.ID, "plus") && !db.HasFeature(dbpool, user.ID, "bouncer") {
					err := fmt.Errorf("chat requires pico+ or bouncer access")
					pssh.GetLogger(sesh).Error("chat access denied")
					sesh.Fatal(err)
					return err
				}

				if err := shared.RunSenpai(sesh, dbpool, user); err != nil {
					sesh.Fatal(err)
					return err
				}
				return nil
			}

			opts := Cmd{
				Session:    sesh,
				SshSession: sesh,
				User:       user,
				Log:        pssh.GetLogger(sesh),
				Dbpool:     dbpool,
				Write:      false,
				Scopes:     shared.SessionScopes(sesh),

				DomainTargets: handler.DomainTargets,
			}

			cmd := strings.TrimSpace(args[0])
			if len(args) == 1 {
				switch cmd {
				case "help":
					opts.help()
					return nil
				case "user":
					opts.user()
					return nil
				case "logs":
					opts.Log = handler.Logger
					err = opts.logs(sesh.Context())
					if err != nil {
						sesh.Fatal(err)
					}
					return nil
				case "dns-check":
					sesh.Fatal(fmt.Errorf("must provide a domain name (`dns-check example.com`)"))
					return nil
				// access_logs is the command's old name.
				case "access-logs", "access_logs":
					err = opts.accessLogs(sesh.Context())
					if err != nil {
						sesh.Fatal(err)
					}
					return nil
				case "notifications":
					err = opts.notifications()
					if err != nil {
						sesh.Fatal(err)
					}
					return nil
				}
			}

			if cmd == "certs" {
				err = opts.certs(args[1:])
				if err != nil {
					sesh.Fatal(err)
				}
				return nil
			}

			if cmd == "invite" {
				err = opts.invite(args[1:])
				if err != nil {
					sesh.Fatal(err)
				}
				return nil
			}

			if cmd == "dns-check" {
				err = opts.dnsCheck(args[1])
				if err != nil {
					sesh.Fatal(err)
				}
				return nil
			}

			if cmd == "not-found" {
				if len(args) < 3 {
					sesh.Fatal(fmt.Errorf("must provide host name and interval (`month` or `year`)"))
					return nil
				}
				err = opts.notFound(args[1], args[2])
				if err != nil {
					sesh.Fatal(err)
				}
				return nil
			}

			if passthrough(cmd) {
				return next(sesh)
			}

			opts.help()
			sesh.Fatal(fmt.Errorf("unknown command: %s", cmd))
			return nil
		}
	}
}

// passthrough reports whether a later middleware handles cmd. Anything else
// would reach the upload middleware, which waits on stdin.
func passthrough(cmd string) bool {
	switch cmd {
	case "scp", "rsync", "command":
		return true
	}
	return filepath.Base(cmd) == "authorized_keys"
}
