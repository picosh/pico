package tui

import (
	"strings"
	"testing"

	"go.rockorager.dev/vaxis"
	"go.rockorager.dev/vaxis/vxfw"
)

func typeText(tf *TextField, s string) {
	for _, r := range s {
		_, _ = tf.HandleEvent(vaxis.Key{Keycode: r, Text: string(r), EventType: vaxis.EventPaste}, vxfw.TargetPhase)
	}
}

func drawField(t *testing.T, tf *TextField, width uint16) (string, int) {
	t.Helper()
	surf, err := tf.Draw(vxfw.DrawContext{Characters: vaxis.Characters, Max: vxfw.Size{Width: width, Height: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, cell := range surf.Buffer {
		b.WriteString(cell.Grapheme)
	}
	return b.String(), int(surf.Cursor.Col)
}

// A value wider than the field scrolls so the cursor stays on screen.
func TestTextFieldScrollsToCursor(t *testing.T) {
	tf := NewTextField()
	typeText(tf, "abcdefghijklmnopqrstuvwxyz")

	got, col := drawField(t, tf, 10)
	if got != "rstuvwxyz" || col != 9 {
		t.Fatalf("end: drew %q with cursor at %d", got, col)
	}

	_, _ = tf.HandleEvent(vaxis.Key{Keycode: vaxis.KeyHome}, vxfw.TargetPhase)
	got, col = drawField(t, tf, 10)
	if got != "abcdefghij" || col != 0 {
		t.Fatalf("home: drew %q with cursor at %d", got, col)
	}

	// Moving within the visible part doesn't scroll.
	for range 12 {
		_, _ = tf.HandleEvent(vaxis.Key{Keycode: vaxis.KeyRight}, vxfw.TargetPhase)
	}
	got, col = drawField(t, tf, 10)
	if got != "defghijklm" || col != 9 {
		t.Fatalf("right: drew %q with cursor at %d", got, col)
	}
	_, _ = tf.HandleEvent(vaxis.Key{Keycode: vaxis.KeyLeft}, vxfw.TargetPhase)
	got, col = drawField(t, tf, 10)
	if got != "defghijklm" || col != 8 {
		t.Fatalf("left: drew %q with cursor at %d", got, col)
	}
}

func TestTextFieldEditing(t *testing.T) {
	tf := NewTextField()
	typeText(tf, "hello world")
	keys := []vaxis.Key{
		{Keycode: vaxis.KeyBackspace},
		{Keycode: 'a', Modifiers: vaxis.ModCtrl},
		{Keycode: vaxis.KeyDelete},
		{Keycode: vaxis.KeyEnd},
	}
	for _, k := range keys {
		_, _ = tf.HandleEvent(k, vxfw.TargetPhase)
	}
	typeText(tf, "!")
	if tf.Value != "ello worl!" {
		t.Fatalf("value = %q", tf.Value)
	}
	for range 5 {
		_, _ = tf.HandleEvent(vaxis.Key{Keycode: vaxis.KeyLeft}, vxfw.TargetPhase)
	}
	_, _ = tf.HandleEvent(vaxis.Key{Keycode: 'k', Modifiers: vaxis.ModCtrl}, vxfw.TargetPhase)
	if tf.Value != "ello " {
		t.Fatalf("ctrl+k: value = %q", tf.Value)
	}
	_, _ = tf.HandleEvent(vaxis.Key{Keycode: vaxis.KeyLeft}, vxfw.TargetPhase)
	_, _ = tf.HandleEvent(vaxis.Key{Keycode: 'u', Modifiers: vaxis.ModCtrl}, vxfw.TargetPhase)
	if tf.Value != " " || tf.cursor != 0 {
		t.Fatalf("ctrl+u: value = %q, cursor %d", tf.Value, tf.cursor)
	}
	// Enter belongs to the page, so a failed submit keeps the value.
	cmd, _ := tf.HandleEvent(vaxis.Key{Keycode: vaxis.KeyEnter}, vxfw.TargetPhase)
	if cmd != nil || tf.Value != " " {
		t.Fatalf("enter changed the field: %q", tf.Value)
	}
}

// A value set directly, as some pages and tests do, still edits cleanly.
func TestTextFieldValueSetDirectly(t *testing.T) {
	tf := NewTextField()
	tf.Value = "abc"
	_, _ = tf.HandleEvent(vaxis.Key{Keycode: vaxis.KeyEnd}, vxfw.TargetPhase)
	_, _ = tf.HandleEvent(vaxis.Key{Keycode: vaxis.KeyBackspace}, vxfw.TargetPhase)
	if tf.Value != "ab" {
		t.Fatalf("value = %q", tf.Value)
	}
}
