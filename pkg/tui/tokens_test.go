package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/picosh/pico/pkg/db"
	"go.rockorager.dev/vaxis"
	"go.rockorager.dev/vaxis/vxfw"
	"go.rockorager.dev/vaxis/vxfw/richtext"
)

type tokenTestDB struct {
	db.DB
	err     error
	tokens  []*db.Token
	deleted []string
	created int
}

func (d *tokenTestDB) InsertToken(string, string) (string, error) {
	d.created++
	return "fixture-token", d.err
}

func (d *tokenTestDB) FindTokensByUser(string) ([]*db.Token, error) {
	return d.tokens, nil
}

func (d *tokenTestDB) RemoveToken(id string) error {
	d.deleted = append(d.deleted, id)
	d.tokens = slices.DeleteFunc(d.tokens, func(token *db.Token) bool { return token.ID == id })
	return nil
}

func commandConsumes(cmd vxfw.Command) bool {
	switch cmd := cmd.(type) {
	case vxfw.ConsumeEventCmd:
		return true
	case vxfw.BatchCmd:
		for _, child := range cmd {
			if commandConsumes(child) {
				return true
			}
		}
	}
	return false
}

func TestTokenCreationErrorCanRetry(t *testing.T) {
	pool := &tokenTestDB{err: errors.New("fixture database failure")}
	page := NewAddTokenPage(&SharedModel{Dbpool: pool, User: &db.User{ID: "fixture"}})
	page.input.input.Value = "fixture-name"
	cmd, err := page.CaptureEvent(vaxis.Key{Keycode: vaxis.KeyEnter})
	if err != nil || !errors.Is(page.err, pool.err) {
		t.Fatalf("creation error should stay on the page: handler=%v, page=%v", err, page.err)
	}
	if !commandConsumes(cmd) || page.input.GetValue() != "fixture-name" || page.focus != "input" || page.token != "" {
		t.Fatal("failed submission did not preserve the form for retry")
	}
	pool.err = nil
	cmd, err = page.CaptureEvent(vaxis.Key{Keycode: vaxis.KeyEnter})
	if err != nil || page.err != nil || page.token != "fixture-token" || !commandConsumes(cmd) || pool.created != 2 {
		t.Fatalf("retry failed: handler=%v, page=%v, token=%q, attempts=%d", err, page.err, page.token, pool.created)
	}
	_, _ = page.HandleEvent(PageOut{}, vxfw.TargetPhase)
	if page.token != "" {
		t.Fatal("token remained visible after leaving the page")
	}
}

func TestTokenDeleteKeepsOriginalTarget(t *testing.T) {
	now := time.Now()
	pool := &tokenTestDB{tokens: []*db.Token{
		{ID: "first", Name: "first", CreatedAt: &now},
		{ID: "second", Name: "second", CreatedAt: &now},
		{ID: "third", Name: "third", CreatedAt: &now},
	}}
	page := NewTokensPage(&SharedModel{Dbpool: pool, User: &db.User{ID: "fixture"}})
	_, _ = page.HandleEvent(PageIn{}, vxfw.TargetPhase)
	_, _ = page.HandleEvent(vaxis.Key{Keycode: 'x'}, vxfw.BubblePhase)
	page.list.SetCursor(2)
	_, _ = page.HandleEvent(vaxis.Key{Keycode: 'y'}, vxfw.BubblePhase)
	if !slices.Equal(pool.deleted, []string{"first"}) {
		t.Fatalf("deleted %v, want first", pool.deleted)
	}
	if page.list.Cursor() != 1 || page.getWidget(page.list.Cursor(), page.list.Cursor()) == nil {
		t.Fatal("cursor did not move to the remaining last item")
	}
	_, _ = page.HandleEvent(vaxis.Key{Keycode: 'x'}, vxfw.BubblePhase)
	_, _ = page.HandleEvent(PageOut{}, vxfw.TargetPhase)
	_, _ = page.HandleEvent(vaxis.Key{Keycode: 'y'}, vxfw.BubblePhase)
	if len(pool.deleted) != 1 {
		t.Fatal("deletion remained armed after leaving the page")
	}
}

func TestTokensPageFiltersExpiredTokens(t *testing.T) {
	now := time.Now()
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	pool := &tokenTestDB{tokens: []*db.Token{
		{ID: "expired", Name: "expired", CreatedAt: &now, ExpiresAt: &past},
		{ID: "active", Name: "active", CreatedAt: &now, ExpiresAt: &future},
	}}
	page := NewTokensPage(&SharedModel{Dbpool: pool, User: &db.User{ID: "fixture"}})
	press := func(key rune) {
		t.Helper()
		if _, err := page.HandleEvent(vaxis.Key{Keycode: key}, vxfw.BubblePhase); err != nil {
			t.Fatal(err)
		}
	}
	checkRow := func(index uint, want string) {
		t.Helper()
		row := page.getWidget(index, index).(*richtext.RichText)
		var content strings.Builder
		for _, segment := range row.Content {
			content.WriteString(segment.Text)
		}
		if !strings.HasSuffix(content.String(), want) {
			t.Fatalf("row = %q, want expiration %q", content.String(), want)
		}
	}

	_, _ = page.HandleEvent(PageIn{}, vxfw.TargetPhase)
	if len(page.tokens) != 1 || page.tokens[0].ID != "active" {
		t.Fatal("the token list should open with only the active token")
	}
	checkRow(0, "Expires: "+future.UTC().Format("2006-01-02 15:04 UTC"))

	press('e')
	if len(page.tokens) != 2 || page.tokens[0].ID != "expired" {
		t.Fatal("showing expired tokens should restore the expired token")
	}
	if page.list.Cursor() != 1 {
		t.Fatal("showing expired tokens should keep the active token selected")
	}
	checkRow(0, "Expired: "+past.UTC().Format("2006-01-02 15:04 UTC"))

	page.list.SetCursor(0)
	press('x')
	press('e')
	press('y')
	if len(pool.deleted) != 0 || page.pendingDelete != nil || len(page.tokens) != 1 {
		t.Fatal("hiding expired tokens should clear any pending deletion")
	}
	press('e')
	page.list.SetCursor(0)
	press('x')
	press('y')
	if !slices.Equal(pool.deleted, []string{"expired"}) || len(page.tokens) != 1 {
		t.Fatal("an expired token should be deletable while it is visible")
	}
}
