package tui

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gorilla/feeds"
	"go.rockorager.dev/vaxis"
	"go.rockorager.dev/vaxis/vxfw"
)

func TestNotificationsMenuRegistered(t *testing.T) {
	if !slices.Contains(menuChoices, "notifications") {
		t.Fatal("menuChoices missing notifications")
	}
}

func TestNotificationsFocusStates(t *testing.T) {
	page := NewNotificationsPage(nil)
	ctx := vxfw.DrawContext{Characters: vaxis.Characters, Max: vxfw.Size{Width: 80, Height: 20}}
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	for _, state := range []string{"empty", "loading", "error", "populated"} {
		t.Run(state, func(t *testing.T) {
			page.loading = state == "loading"
			page.err = nil
			page.items = nil
			if state == "error" {
				page.err = errors.New("fixture failure")
			}
			if state == "populated" {
				page.items = []*feeds.Item{
					{
						Title:   "pico+ activated",
						Created: now,
						Content: "<p>Hello <code>pico+</code></p>",
					},
				}
			}
			surface, err := page.Draw(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertFocusMounted(t, surface, vxfw.FocusWidgetCmd(page.list))
		})
	}
}

func TestNotificationsResultsIgnoreStaleRequests(t *testing.T) {
	page := NewNotificationsPage(nil)
	app := &App{page: "notifications", pages: map[string]vxfw.Widget{"notifications": page}}
	page.request = 2
	page.loading = true

	_, _ = app.CaptureEvent(NotificationsLoaded{Request: 1, Err: errors.New("stale failure")})
	if !page.loading || page.err != nil {
		t.Fatal("stale response changed the loading state")
	}

	cmd, err := app.CaptureEvent(NotificationsLoaded{
		Request: 2,
		Items: []*feeds.Item{
			{Title: "connect tuns event for tun-1", Content: "Tunnel ID: tun-1"},
		},
	})
	if err != nil || !commandConsumes(cmd) || page.loading || len(page.items) != 1 {
		t.Fatal("current response was not applied")
	}
}
