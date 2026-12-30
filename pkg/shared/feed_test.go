package shared

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/feeds"
	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/db/stub"
)

type feedTestDB struct {
	*stub.StubDB
	plus     *db.FeatureFlag
	tunsLogs []*db.TunsEventLog
}

func (d *feedTestDB) FindFeature(userID, name string) (*db.FeatureFlag, error) {
	if name == "plus" && d.plus != nil {
		return d.plus, nil
	}
	return nil, db.ErrNameTaken
}

func (d *feedTestDB) FindTunsEventLogs(userID string) ([]*db.TunsEventLog, error) {
	return d.tunsLogs, nil
}

func TestFormatFeedContent(t *testing.T) {
	expires := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)

	t.Run("pico+ activation skips head and style", func(t *testing.T) {
		got := FormatFeedContent(PicoPlusFeed(expires))
		for _, want := range []string{
			"Thanks for joining pico+!",
			"2027-01-15",
			"pico.sh/getting-started#next-steps",
			"contact us (https://pico.sh/contact)",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("got %q, missing %q", got, want)
			}
		}
		for _, unwanted := range []string{"background-color", "<p>", "<h1>", "pico+ activated"} {
			if strings.Contains(got, unwanted) {
				t.Errorf("got %q, unexpectedly contains %q", got, unwanted)
			}
		}
		if strings.Contains(got, "(https://pico.sh/getting-started#next-steps)") {
			t.Errorf("duplicated link URL in %q", got)
		}
	})

	t.Run("expiration notice formats list and skips bogus href", func(t *testing.T) {
		got := FormatFeedContent(PicoPlusExpirationFeed(expires, "1-week", "https://auth.pico.sh/checkout/alice"))
		for _, want := range []string{
			"pico+ 1-week expiration notification!",
			"- revoke access to https://tuns.sh",
			"- reject new sites being created for pgs.sh",
			"- revoke access to our IRC bouncer",
			"purchase pico+ (https://auth.pico.sh/checkout/alice)",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("got %q, missing %q", got, want)
			}
		}
		if strings.Contains(got, "(https)") {
			t.Errorf("unexpected bogus href in %q", got)
		}
	})

	t.Run("tuns breaks and entities and control chars", func(t *testing.T) {
		raw := "Line &amp; 1<br />\nLine 2\x1b[31m"
		got := FormatFeedContent(raw)
		want := "Line & 1\nLine 2[31m"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

func TestFormatFeedText(t *testing.T) {
	if got := FormatFeedText(nil); got != "" {
		t.Fatalf("got %q for nil feed", got)
	}
	if got := FormatFeedText(&feeds.Feed{}); got != "" {
		t.Fatalf("got %q for empty feed", got)
	}

	t1 := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	feed := &feeds.Feed{
		Items: []*feeds.Item{
			{
				Title:   "First item\x1b[2J",
				Created: t1,
				Content: "Alpha<br />Beta",
			},
			{
				Title:       "Second item",
				Created:     t2,
				Description: "<p>Fallback body</p>",
			},
		},
	}
	got := FormatFeedText(feed)
	want := "First item[2J\n2026-12-30T10:00:00Z\n\nAlpha\nBeta\n\n---\n\nSecond item\n2026-12-20T10:00:00Z\n\nFallback body"
	if got != want {
		t.Fatalf("got:\n%s\n\nwant:\n%s", got, want)
	}
}

func TestUserFeedFormattingRoundTrip(t *testing.T) {
	now := time.Now().UTC()
	created := now.AddDate(0, -11, -25)
	expires := now.AddDate(0, 0, 5)
	testDB := &feedTestDB{
		StubDB: stub.NewStubDB(slog.New(slog.DiscardHandler)),
		plus: &db.FeatureFlag{
			Name:      "plus",
			CreatedAt: &created,
			ExpiresAt: &expires,
		},
		tunsLogs: []*db.TunsEventLog{
			{
				EventType:      "connect",
				ConnectionType: "ssh",
				RemoteAddr:     "127.0.0.1",
				TunnelType:     "tcp",
				TunnelID:       "tun-1",
				ServerID:       "tuns-1",
				CreatedAt:      &now,
			},
		},
	}
	user := &db.User{ID: "u1", Name: "alice"}
	feed, err := UserFeed(testDB, user, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(feed.Items) != 4 {
		t.Fatalf("got %d items, want 4 (tuns + 1-week + 1-month + activation)", len(feed.Items))
	}
	out := FormatFeedText(feed)
	for _, want := range []string{
		"connect tuns event for tun-1",
		"Tunnel ID: tun-1",
		"pico+ 1-week expiration notice",
		"pico+ 1-month expiration notice",
		"pico+ membership activated on ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}
