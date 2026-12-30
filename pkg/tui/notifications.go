package tui

import (
	"fmt"
	"time"

	"github.com/gorilla/feeds"
	"github.com/picosh/pico/pkg/shared"
	"go.rockorager.dev/vaxis"
	"go.rockorager.dev/vaxis/vxfw"
	"go.rockorager.dev/vaxis/vxfw/list"
	"go.rockorager.dev/vaxis/vxfw/richtext"
	"go.rockorager.dev/vaxis/vxfw/text"
)

type NotificationsLoaded struct {
	Request uint64
	Items   []*feeds.Item
	Err     error
}

type NotificationsPage struct {
	shared *SharedModel

	list    *list.Dynamic
	items   []*feeds.Item
	loading bool
	request uint64
	err     error
}

func NewNotificationsPage(shrd *SharedModel) *NotificationsPage {
	page := &NotificationsPage{
		shared: shrd,
	}
	page.list = &list.Dynamic{Builder: page.getWidget, DrawCursor: true, Gap: 1}
	return page
}

func (m *NotificationsPage) Footer() []Shortcut {
	return []Shortcut{
		{Shortcut: "j/k", Text: "scroll"},
		{Shortcut: "^r", Text: "refresh"},
		{Shortcut: "g", Text: "top"},
		{Shortcut: "G", Text: "bottom"},
	}
}

func (m *NotificationsPage) HandleEvent(ev vaxis.Event, phase vxfw.EventPhase) (vxfw.Command, error) {
	switch msg := ev.(type) {
	case PageIn:
		m.fetchNotifications()
		return vxfw.FocusWidgetCmd(m.list), nil
	case PageOut:
		m.request++
		m.loading = false
	case NotificationsLoaded:
		if msg.Request != m.request {
			return nil, nil
		}
		m.loading = false
		m.items = msg.Items
		m.err = msg.Err
		m.list.SetCursor(0)
		return vxfw.RedrawCmd{}, nil
	case vaxis.Key:
		if msg.Matches('r', vaxis.ModCtrl) {
			m.fetchNotifications()
			return vxfw.RedrawCmd{}, nil
		}
		if msg.Matches('g') {
			if len(m.items) > 0 {
				m.list.SetCursor(0)
				return vxfw.RedrawCmd{}, nil
			}
		}
		if msg.Matches('G') {
			if len(m.items) > 0 {
				m.list.SetCursor(uint(len(m.items) - 1))
				return vxfw.RedrawCmd{}, nil
			}
		}
	}
	return nil, nil
}

func (m *NotificationsPage) fetchNotifications() {
	m.request++
	if m.shared == nil || m.shared.User == nil {
		m.err = fmt.Errorf("no user found")
		m.loading = false
		return
	}

	m.loading = true
	m.err = nil
	m.list.SetCursor(0)
	request := m.request
	user := m.shared.User
	pool, app := m.shared.Dbpool, m.shared.App
	go func() {
		feed, err := shared.UserFeed(pool, user, "")
		var items []*feeds.Item
		if feed != nil {
			items = feed.Items
		}
		app.PostEvent(NotificationsLoaded{Request: request, Items: items, Err: err})
	}()
}

func (m *NotificationsPage) Draw(ctx vxfw.DrawContext) (vxfw.Surface, error) {
	w := ctx.Max.Width
	h := ctx.Max.Height
	root := vxfw.NewSurface(w, h, m)
	ah := 0

	info := text.New("Notifications from your private feed, including pico+ updates and tuns events.")
	brd := NewBorder(info)
	brd.Label = "desc"
	brdSurf, _ := brd.Draw(ctx)
	root.AddChild(0, ah, brdSurf)
	ah += int(brdSurf.Size.Height)

	listPane := NewBorder(m.list)
	listPane.Label = "notifications"
	listPane.Style = vaxis.Style{Foreground: oj}
	listSurf, _ := listPane.Draw(createDrawCtx(ctx, int(ctx.Max.Height)-ah))
	root.AddChild(0, ah, listSurf)

	return root, nil
}

func (m *NotificationsPage) getWidget(i uint, cursor uint) vxfw.Widget {
	if m.loading || m.err != nil || len(m.items) == 0 {
		if i != 0 {
			return nil
		}
		if m.loading {
			return text.New("Loading ...")
		}
		if m.err != nil {
			txt := text.New(fmt.Sprintf("ERROR: %s", m.err))
			txt.Style = vaxis.Style{Foreground: red}
			return txt
		}
		return text.New("No notifications found.")
	}

	if int(i) >= len(m.items) {
		return nil
	}

	return notificationToWidget(m.items[i], i == cursor)
}

func notificationToWidget(item *feeds.Item, isSelected bool) vxfw.Widget {
	titleStyle := vaxis.Style{Foreground: green}
	if isSelected {
		titleStyle = vaxis.Style{Foreground: fuschia}
	}

	segs := []vaxis.Segment{}
	title := shared.SanitizeTerminalText(item.Title)
	if title != "" {
		segs = append(segs, vaxis.Segment{Text: title, Style: titleStyle})
	}
	if !item.Created.IsZero() {
		if len(segs) > 0 {
			segs = append(segs, vaxis.Segment{Text: "\n"})
		}
		segs = append(segs, vaxis.Segment{
			Text:  item.Created.Format(time.RFC3339),
			Style: vaxis.Style{Foreground: grey},
		})
	}
	body := shared.FeedItemContent(item)
	if body != "" {
		if len(segs) > 0 {
			segs = append(segs, vaxis.Segment{Text: "\n\n"})
		}
		segs = append(segs, vaxis.Segment{Text: body})
	}

	return richtext.New(segs)
}
