package tui

import (
	"crypto/ed25519"
	"slices"
	"strings"
	"testing"

	"github.com/picosh/pico/pkg/db"
	"go.rockorager.dev/vaxis"
	"go.rockorager.dev/vaxis/vxfw"
	"golang.org/x/crypto/ssh"
)

type pubkeyTestDB struct {
	db.DB
	keys    []*db.PublicKey
	deleted []string
}

func (d *pubkeyTestDB) FindKeysByUser(*db.User) ([]*db.PublicKey, error) {
	return d.keys, nil
}

func (d *pubkeyTestDB) RemoveKeys(ids []string) error {
	d.deleted = append(d.deleted, ids...)
	d.keys = slices.DeleteFunc(d.keys, func(key *db.PublicKey) bool { return slices.Contains(ids, key.ID) })
	return nil
}

func TestPubkeyDeleteKeepsOriginalTarget(t *testing.T) {
	pool := &pubkeyTestDB{keys: []*db.PublicKey{{ID: "first"}, {ID: "second"}}}
	page := NewPubkeysPage(&SharedModel{Dbpool: pool, User: &db.User{ID: "fixture"}})
	_, _ = page.HandleEvent(PageIn{}, vxfw.TargetPhase)
	_, _ = page.HandleEvent(vaxis.Key{Keycode: 'x'}, vxfw.BubblePhase)
	page.list.SetCursor(1)
	_, _ = page.HandleEvent(vaxis.Key{Keycode: 'y'}, vxfw.BubblePhase)
	if !slices.Equal(pool.deleted, []string{"first"}) || page.list.Cursor() != 0 {
		t.Fatalf("deleted %v, cursor %d", pool.deleted, page.list.Cursor())
	}
	_, _ = page.HandleEvent(vaxis.Key{Keycode: 'x'}, vxfw.BubblePhase)
	_, _ = page.HandleEvent(vaxis.Key{Keycode: 'y'}, vxfw.BubblePhase)
	if len(pool.deleted) != 1 || page.err == nil {
		t.Fatal("last public key was not protected")
	}
}

func (d *pubkeyTestDB) InsertPublicKey(userID, key, name string) error {
	d.keys = append(d.keys, &db.PublicKey{ID: "added", UserID: userID, Key: key, Name: name})
	return nil
}

type navApp struct {
	Application
	to []string
}

func (a *navApp) PostEvent(ev vaxis.Event) {
	if nav, ok := ev.(Navigate); ok {
		a.to = append(a.to, nav.To)
	}
}

// Pasting a key shows its fingerprint and fills in an editable name, and the
// newline at the end of the paste doesn't submit it.
func TestAddPubkeyPasteThenRename(t *testing.T) {
	signer, err := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
	if err != nil {
		t.Fatal(err)
	}
	pub := signer.PublicKey()
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) + " laptop\n"

	pool := &pubkeyTestDB{}
	app := &navApp{}
	page := NewAddPubkeyPage(&SharedModel{Dbpool: pool, User: &db.User{ID: "fixture"}, App: app})
	_, _ = page.HandleEvent(PageIn{}, vxfw.TargetPhase)

	for _, r := range line {
		key := vaxis.Key{Keycode: r, Text: string(r), EventType: vaxis.EventPaste}
		if r == '\n' {
			key = vaxis.Key{Keycode: vaxis.KeyEnter, EventType: vaxis.EventPaste}
		}
		if cmd, _ := page.CaptureEvent(key); commandConsumes(cmd) {
			continue
		}
		_, _ = page.input.input.HandleEvent(key, vxfw.TargetPhase)
	}
	if len(pool.keys) != 0 {
		t.Fatal("the pasted newline submitted the key")
	}
	if page.parsed == nil || ssh.FingerprintSHA256(page.parsed) != ssh.FingerprintSHA256(pub) {
		t.Fatal("pasted key was not parsed for the preview")
	}
	if page.name.GetValue() != "laptop" {
		t.Fatalf("name = %q, want the key's comment", page.name.GetValue())
	}

	_, _ = page.HandleEvent(vaxis.Key{Keycode: vaxis.KeyTab}, vxfw.BubblePhase)
	if page.focus != "name" || !page.name.Focused() || page.input.Focused() {
		t.Fatalf("focus = %s after tab", page.focus)
	}
	typeText(page.name.input, " 2")
	if _, err := page.CaptureEvent(vaxis.Key{Keycode: vaxis.KeyEnter}); err != nil {
		t.Fatal(err)
	}
	if len(pool.keys) != 1 || pool.keys[0].Name != "laptop 2" {
		t.Fatalf("keys = %+v", pool.keys)
	}
	if !slices.Equal(app.to, []string{"pubkeys"}) {
		t.Fatalf("navigated to %v", app.to)
	}
}

// A key that doesn't parse stays in the field so it can be fixed.
func TestAddPubkeyErrorKeepsInput(t *testing.T) {
	pool := &pubkeyTestDB{}
	page := NewAddPubkeyPage(&SharedModel{Dbpool: pool, User: &db.User{ID: "fixture"}, App: &navApp{}})
	_, _ = page.HandleEvent(PageIn{}, vxfw.TargetPhase)
	typeText(page.input.input, "ssh-ed25519 nope")
	cmd, _ := page.CaptureEvent(vaxis.Key{Keycode: vaxis.KeyEnter})
	if !commandConsumes(cmd) || page.err == nil || page.input.GetValue() != "ssh-ed25519 nope" {
		t.Fatalf("err = %v, value = %q", page.err, page.input.GetValue())
	}
}
