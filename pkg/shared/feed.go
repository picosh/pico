package shared

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/gorilla/feeds"
	"github.com/picosh/pico/pkg/db"
	"golang.org/x/net/html"
)

func genUserFeedTmpl(title, msg string) string {
	return fmt.Sprintf(`
<html>
	<head>
		<title>%s</title>
		<style>
			code {
				background-color: #ddd;
				border-radius: 5px;
				padding: 1px 3px;
			}
		</style>
	</head>
	<body>
		%s
	</body>
</html>
`, title, msg)
}

func PicoPlusFeed(expiration time.Time) string {
	msg := fmt.Sprintf(`<h1>Thanks for joining <code>pico+</code>!</h1>
<p>
	You now have access to all our premium services until <strong>%s</strong>.
</p>
<p>
	We will send you <code>pico+</code> expiration notifications through this RSS feed.
	Go to <a href="https://pico.sh/getting-started#next-steps">pico.sh/getting-started#next-steps</a>
	to start using our services.
</p>
<p>
	If you have any questions, please do not hesitate to <a href="https://pico.sh/contact">contact us</a>.
</p>`, expiration.Format(time.DateOnly))
	return genUserFeedTmpl("pico+ activated", msg)
}

func PicoPlusExpirationFeed(expiration time.Time, txt string, plusLink string) string {
	title := fmt.Sprintf("pico+ %s expiration notification!", txt)
	msg := fmt.Sprintf(`<h1>%s</h1>
<p>
	Your <code>pico+</code> membership will expire on <strong>%s</strong>.
</p>
<p>
	If your pico+ membership expires then we will:

	<ul>
		<li>revoke access to <a href="https">https://tuns.sh</a></li>
		<li>reject new sites being created for <a href="https://pgs.sh">pgs.sh</a></li>
		<li>revoke access to our IRC bouncer</li>
	</ul>
</p>
<p>
	In order to continue using our premium services, you need to purchase another year:
	<a href="%s">purchase pico+</a>
</p>
<p>
	If you have any questions, please do not hesitate to <a href="https://pico.sh/contact">contact us</a>.
</p>`, title, expiration.Format(time.DateOnly), plusLink)
	return genUserFeedTmpl(title, msg)
}

func UserFeed(me db.DB, user *db.User, token string) (*feeds.Feed, error) {
	href := fmt.Sprintf("https://auth.pico.sh/rss/%s", token)

	feed := &feeds.Feed{
		Title:       "pico+",
		Link:        &feeds.Link{Href: href},
		Description: "get notified of important membership updates",
		Author:      &feeds.Author{Name: "team pico"},
	}
	var feedItems []*feeds.Item

	now := time.Now()
	ff, err := me.FindFeature(user.ID, "plus")
	if err != nil {
		// still want to send an empty feed
	} else {
		createdAt := ff.CreatedAt
		createdAtStr := createdAt.Format(time.RFC3339)
		id := fmt.Sprintf("pico-plus-activated-%d", createdAt.Unix())
		content := PicoPlusFeed(*ff.ExpiresAt)
		plus := &feeds.Item{
			Id:          id,
			Title:       fmt.Sprintf("pico+ membership activated on %s", createdAtStr),
			Link:        &feeds.Link{Href: "https://pico.sh"},
			Content:     content,
			Created:     *createdAt,
			Updated:     *createdAt,
			Description: content,
			Author:      &feeds.Author{Name: "team pico"},
		}
		feedItems = append(feedItems, plus)

		oneMonthWarning := ff.ExpiresAt.AddDate(0, -1, 0)
		mo := genFeedItem(user.Name, now, *ff.ExpiresAt, oneMonthWarning, "1-month")
		if mo != nil {
			feedItems = append(feedItems, mo)
		}

		oneWeekWarning := ff.ExpiresAt.AddDate(0, 0, -7)
		wk := genFeedItem(user.Name, now, *ff.ExpiresAt, oneWeekWarning, "1-week")
		if wk != nil {
			feedItems = append(feedItems, wk)
		}

		oneDayWarning := ff.ExpiresAt.AddDate(0, 0, -2)
		day := genFeedItem(user.Name, now, *ff.ExpiresAt, oneDayWarning, "1-day")
		if day != nil {
			feedItems = append(feedItems, day)
		}
	}

	tunsLogs, _ := me.FindTunsEventLogs(user.ID)
	for _, eventLog := range tunsLogs {
		content := fmt.Sprintf(`Created At: %s<br />
Event type: %s<br />
Connection type: %s<br />
Remote addr: %s<br />
Tunnel type: %s<br />
Tunnel ID: %s<br />
Server: %s`,
			eventLog.CreatedAt.Format(time.RFC3339), eventLog.EventType, eventLog.ConnectionType,
			eventLog.RemoteAddr, eventLog.TunnelType, eventLog.TunnelID, eventLog.ServerID,
		)
		logItem := &feeds.Item{
			Id: fmt.Sprintf("%d", eventLog.CreatedAt.Unix()),
			Title: fmt.Sprintf(
				"%s tuns event for %s",
				eventLog.EventType, eventLog.TunnelID,
			),
			Link:        &feeds.Link{Href: "https://pico.sh"},
			Content:     content,
			Created:     *eventLog.CreatedAt,
			Updated:     *eventLog.CreatedAt,
			Description: content,
			Author:      &feeds.Author{Name: "team pico"},
		}
		feedItems = append(feedItems, logItem)
	}

	sort.Slice(feedItems, func(i, j int) bool {
		return feedItems[i].Created.After(feedItems[j].Created)
	})

	feed.Items = feedItems
	return feed, nil
}

func genFeedItem(userName string, now time.Time, expiresAt time.Time, warning time.Time, txt string) *feeds.Item {
	if now.After(warning) {
		content := PicoPlusExpirationFeed(
			expiresAt,
			txt,
			"https://auth.pico.sh/checkout/"+userName,
		)
		return &feeds.Item{
			Id:          fmt.Sprintf("%d", warning.Unix()),
			Title:       fmt.Sprintf("pico+ %s expiration notice", txt),
			Link:        &feeds.Link{Href: "https://pico.sh"},
			Content:     content,
			Created:     warning,
			Updated:     warning,
			Description: content,
			Author:      &feeds.Author{Name: "team pico"},
		}
	}

	return nil
}

// FeedItemContent returns a feed item's formatted plain-text body.
func FeedItemContent(item *feeds.Item) string {
	if item == nil {
		return ""
	}
	raw := item.Content
	if raw == "" {
		raw = item.Description
	}
	return FormatFeedContent(raw)
}

// FormatFeedText formats a feed for plain terminal output.
func FormatFeedText(feed *feeds.Feed) string {
	if feed == nil || len(feed.Items) == 0 {
		return ""
	}
	parts := make([]string, 0, len(feed.Items))
	for _, item := range feed.Items {
		var b strings.Builder
		title := SanitizeTerminalText(item.Title)
		if title != "" {
			b.WriteString(title)
		}
		if !item.Created.IsZero() {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(item.Created.Format(time.RFC3339))
		}
		body := FeedItemContent(item)
		if body != "" {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(body)
		}
		parts = append(parts, b.String())
	}
	return strings.Join(parts, "\n\n---\n\n")
}

// FormatFeedContent converts feed item HTML to plain text for terminal display.
func FormatFeedContent(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return strings.TrimSpace(SanitizeTerminalText(raw))
	}

	var b strings.Builder
	writeFeedHTMLNode(&b, doc)
	return normalizeFeedText(b.String())
}

// SanitizeTerminalText removes control characters except common whitespace.
func SanitizeTerminalText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsControl(r) {
			if r == '\n' || r == '\t' || r == '\r' {
				b.WriteRune(r)
			}
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func writeFeedHTMLNode(b *strings.Builder, n *html.Node) {
	switch n.Type {
	case html.TextNode:
		writeInlineText(b, n.Data)
		return
	case html.ElementNode:
		switch n.Data {
		case "head", "style", "script":
			return
		case "br":
			b.WriteByte('\n')
			return
		case "li":
			ensureNewline(b, 1)
			b.WriteString("- ")
			writeFeedHTMLChildren(b, n)
			ensureNewline(b, 1)
			return
		case "h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "ul", "ol", "blockquote":
			ensureNewline(b, 2)
			writeFeedHTMLChildren(b, n)
			ensureNewline(b, 2)
			return
		case "a":
			start := b.Len()
			writeFeedHTMLChildren(b, n)
			href := htmlAttr(n, "href")
			if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
				href = SanitizeTerminalText(href)
				linkText := strings.TrimSpace(b.String()[start:])
				if linkText != href && !strings.EqualFold(strings.TrimPrefix(href, "https://"), linkText) && !strings.EqualFold(strings.TrimPrefix(href, "http://"), linkText) {
					if linkText != "" {
						b.WriteByte(' ')
					}
					b.WriteByte('(')
					b.WriteString(href)
					b.WriteByte(')')
				}
			}
			return
		}
	}
	writeFeedHTMLChildren(b, n)
}

func writeFeedHTMLChildren(b *strings.Builder, n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		writeFeedHTMLNode(b, c)
	}
}

func htmlAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func writeInlineText(b *strings.Builder, s string) {
	inSpace := b.Len() == 0
	if !inSpace {
		last := b.String()[b.Len()-1]
		inSpace = last == ' ' || last == '\n'
	}
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		inSpace = false
	}
}

func ensureNewline(b *strings.Builder, count int) {
	s := b.String()
	trimmed := strings.TrimRight(s, " ")
	if len(trimmed) != len(s) {
		b.Reset()
		b.WriteString(trimmed)
	}
	if b.Len() == 0 {
		return
	}
	have := 0
	for i := b.Len() - 1; i >= 0 && b.String()[i] == '\n'; i-- {
		have++
	}
	for range count - have {
		b.WriteByte('\n')
	}
}

func normalizeFeedText(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blanks := 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(out) == 0 || blanks >= 1 {
				continue
			}
			blanks++
			out = append(out, "")
			continue
		}
		blanks = 0
		out = append(out, line)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}
