package shared

import (
	"context"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/picosh/pico/pkg/db"

	"github.com/picosh/utils/pipe"
	pipeLogger "github.com/picosh/utils/pipe/log"
)

var DefaultEmail = "hello@pico.sh"

type SitePageData struct {
	Domain  template.URL
	HomeURL template.URL
}

type PageData struct {
	Site SitePageData
}

// CreateURL builds links to users' sites on Domain, as seen from the host a
// request came in on.
type CreateURL struct {
	Protocol        string
	Domain          string
	Subdomain       bool
	UsernameInRoute bool
	HostDomain      string
}

// NewCreateURL builds links that point at users' subdomains.
func NewCreateURL(protocol, domain string) *CreateURL {
	return &CreateURL{
		Protocol:  protocol,
		Domain:    domain,
		Subdomain: true,
	}
}

func CreateURLFromRequest(protocol, domain string, r *http.Request) *CreateURL {
	hostDomain := strings.Split(r.Host, ":")[0]
	appDomain := strings.Split(domain, ":")[0]

	onSubdomain := strings.Contains(hostDomain, appDomain)
	withUserName := !onSubdomain && hostDomain == appDomain

	return &CreateURL{
		Protocol:        protocol,
		Domain:          domain,
		HostDomain:      hostDomain,
		Subdomain:       onSubdomain,
		UsernameInRoute: withUserName,
	}
}

func (c *CreateURL) FullBlogURL(username string) string {
	if c.Subdomain {
		return fmt.Sprintf("%s://%s.%s", c.Protocol, username, c.Domain)
	}

	if c.UsernameInRoute {
		return fmt.Sprintf("/%s", username)
	}

	return fmt.Sprintf("%s://%s", c.Protocol, c.HostDomain)
}

func (c *CreateURL) FullPostURL(username, slug string) string {
	fname := url.PathEscape(strings.TrimLeft(slug, "/"))

	if c.Subdomain {
		return fmt.Sprintf("%s://%s.%s/%s", c.Protocol, username, c.Domain, fname)
	}

	if c.UsernameInRoute {
		return fmt.Sprintf("%s://%s/%s/%s", c.Protocol, c.Domain, username, fname)
	}

	return fmt.Sprintf("%s://%s/%s", c.Protocol, c.HostDomain, fname)
}

func (c *CreateURL) RssBlogURL(username, tag string) string {
	url := ""
	if c.Subdomain {
		url = fmt.Sprintf("%s://%s.%s/rss", c.Protocol, username, c.Domain)
	} else if c.UsernameInRoute {
		url = fmt.Sprintf("/%s/rss", username)
	} else {
		url = "/rss"
	}

	if tag != "" {
		return fmt.Sprintf("%s?tag=%s", url, tag)
	}

	return url
}

func CreateLogger(space string, withPipe bool) *slog.Logger {
	options := &slog.HandlerOptions{
		AddSource:   true,
		Level:       slog.LevelInfo,
		ReplaceAttr: redactLogAttr,
	}
	if strings.EqualFold(os.Getenv("PICO_DEBUG"), "true") {
		options.Level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, options))

	if withPipe {
		writer := pipe.NewReconnectReadWriteCloser(context.Background(), logger, NewPicoPipeClient(), pipeLogger.ID, pipeLogger.PubCommand, 100, 10*time.Millisecond)
		logger = slog.New(slog.NewMultiHandler(logger.Handler(), pipeLogHandler(writer)))
	}

	logger = logger.With("service", space)

	hostname, err := os.Hostname()
	if err == nil && hostname != "" {
		logger = logger.With("hostname", hostname)
	}

	nodename := os.Getenv("NODENAME")
	if nodename != "" {
		logger = logger.With("nodename", nodename)
	}

	slog.SetDefault(logger)

	return logger
}

func pipeLogHandler(writer io.Writer) slog.Handler {
	return slog.NewJSONHandler(writer, &slog.HandlerOptions{
		AddSource:   true,
		Level:       slog.LevelInfo,
		ReplaceAttr: redactLogAttr,
	})
}

func redactLogAttr(_ []string, attr slog.Attr) slog.Attr {
	// The Pipe client logs its key passphrase with its connection settings.
	if _, ok := attr.Value.Any().(*pipe.SSHClientInfo); ok {
		return slog.Attr{}
	}
	return attr
}

func LoggerWithUser(logger *slog.Logger, user *db.User) *slog.Logger {
	return logger.With("user", user.Name, "userId", user.ID)
}

// LogVisibleTo reports whether a live log belongs in the account's feed.
func LogVisibleTo(record map[string]any, account *db.User) bool {
	if account == nil || AnyToBool(record, "hidden") {
		return false
	}

	if adminID := AnyToStr(record, "adminId"); adminID != "" {
		return adminID == account.ID
	}
	if admin := AnyToStr(record, "admin"); admin != "" {
		return admin == account.Name
	}
	name, id := AnyToStr(record, "user"), AnyToStr(record, "userId")
	return (name != "" && name == account.Name) || (id != "" && id == account.ID)
}
