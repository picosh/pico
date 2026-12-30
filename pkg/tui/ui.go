package tui

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	pgsdb "github.com/picosh/pico/pkg/apps/pgs/db"
	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/pssh"
	"github.com/picosh/pico/pkg/shared"
	"go.rockorager.dev/vaxis"
	"go.rockorager.dev/vaxis/vxfw"
	"go.rockorager.dev/vaxis/vxfw/richtext"
)

const (
	adminPrefix = "admin__"
	HOME        = "dash"
)

type Application interface {
	PostEvent(vaxis.Event)
	Suspend() error
	Resume() error
}

type SharedModel struct {
	Logger             *slog.Logger
	Session            *pssh.SSHServerConnSession
	TunsSecret         string
	Dbpool             db.DB
	PgsDB              pgsdb.PgsDB
	User               *db.User
	InvitedBy          string
	PlusFeatureFlag    *db.FeatureFlag
	BouncerFeatureFlag *db.FeatureFlag
	Impersonator       string
	App                Application
}

type Navigate struct{ To string }
type PageIn struct{}
type PageOut struct{}

// sessionClosed quits the TUI once its SSH session ends.
type sessionClosed struct{}

var fuschia = vaxis.HexColor(0xEE6FF8)
var cream = vaxis.HexColor(0xFFFDF5)
var green = vaxis.HexColor(0x04B575)
var grey = vaxis.HexColor(0x5C5C5C)
var red = vaxis.HexColor(0xED567A)

// var white = vaxis.HexColor(0xFFFFFF).
var oj = vaxis.HexColor(0xFFCA80)
var purp = vaxis.HexColor(0xBD93F9)
var black = vaxis.HexColor(0x282A36)

func createDrawCtx(ctx vxfw.DrawContext, h int) vxfw.DrawContext {
	// setting some sane defaults to prevent exceptions
	var height uint16 = 1
	switch {
	case h == -1:
		if ctx.Max.Height < math.MaxUint16 {
			height = ctx.Max.Height
		}
	case h >= 1:
		height = uint16(h)
	}

	var width uint16 = 80
	if ctx.Max.Width < math.MaxUint16 {
		width = ctx.Max.Width
	}

	return vxfw.DrawContext{
		Characters: ctx.Characters,
		Max: vxfw.Size{
			Width:  width,
			Height: height,
		},
	}
}

type App struct {
	shared *SharedModel
	pages  map[string]vxfw.Widget
	page   string
}

func (app *App) CaptureEvent(ev vaxis.Event) (vxfw.Command, error) {
	switch msg := ev.(type) {
	case sessionClosed:
		return vxfw.QuitCmd{}, nil
	case SitesLoaded, SiteStatsLoaded, AccessLogsLoaded, NotificationsLoaded:
		// Results can arrive before the focus path reflects navigation.
		if page, ok := app.GetCurPage().(vxfw.EventHandler); ok {
			cmd, err := page.HandleEvent(ev, vxfw.TargetPhase)
			return vxfw.BatchCmd{cmd, vxfw.ConsumeEventCmd{}}, err
		}
		return vxfw.ConsumeEventCmd{}, nil
	case vaxis.Key:
		if msg.Matches('c', vaxis.ModCtrl) {
			return vxfw.QuitCmd{}, nil
		}
		if msg.Matches(vaxis.KeyEsc) {
			if app.page == "signup" || app.page == HOME {
				return nil, nil
			}
			app.shared.App.PostEvent(Navigate{To: HOME})
		}
	}
	return nil, nil
}

type WidgetFooter interface {
	Footer() []Shortcut
}

func (app *App) GetCurPage() vxfw.Widget {
	return app.pages[app.page]
}

func (app *App) HandleEvent(ev vaxis.Event, phase vxfw.EventPhase) (vxfw.Command, error) {
	switch msg := ev.(type) {
	case vxfw.Init:
		page := HOME
		// no user? kick them to the create account page
		if app.shared.User == nil {
			page = "signup"
		}
		app.shared.App.PostEvent(Navigate{To: page})
		return nil, nil
	case Navigate:
		cmds := []vxfw.Command{}
		cur := app.GetCurPage()
		if cur != nil {
			// send event to page notifying that we are leaving
			cmd, _ := cur.(vxfw.EventHandler).HandleEvent(PageOut{}, vxfw.TargetPhase)
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

		// switch the page
		app.page = msg.To

		next := app.GetCurPage()
		if next != nil {
			// send event to page notifying that we are entering
			cmd, _ := next.(vxfw.EventHandler).HandleEvent(PageIn{}, vxfw.TargetPhase)
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

		cmds = append(
			cmds,
			vxfw.RedrawCmd{},
		)
		return vxfw.BatchCmd(cmds), nil
	}
	return nil, nil
}

// minWidth and minHeight are the smallest terminal the pages are laid out
// for. Sizes are unsigned, so laying out a smaller one wraps around to a
// huge surface.
const (
	minWidth  = 40
	minHeight = 12
)

func (app *App) Draw(ctx vxfw.DrawContext) (vxfw.Surface, error) {
	w := ctx.Max.Width
	h := ctx.Max.Height
	if w < minWidth || h < minHeight {
		root := vxfw.NewSurface(w, h, app)
		msg := fmt.Sprintf("need %dx%d", minWidth, minHeight)
		if int(w) >= len(msg) && h > 0 {
			txt, _ := richtext.New([]vaxis.Segment{{Text: msg}}).Draw(ctx)
			root.AddChild(0, 0, txt)
		}
		return root, nil
	}
	root := vxfw.NewSurface(w, ctx.Min.Height, app)

	ah := 1
	header := NewHeaderWdt(app.shared, app.page)
	headerSurf, _ := header.Draw(vxfw.DrawContext{
		Max:        vxfw.Size{Width: w, Height: 2},
		Characters: ctx.Characters,
	})
	root.AddChild(1, ah, headerSurf)
	ah += int(headerSurf.Size.Height)

	cur := app.GetCurPage()
	if cur != nil {
		pageCtx := vxfw.DrawContext{
			Characters: ctx.Characters,
			Max:        vxfw.Size{Width: ctx.Max.Width - 1, Height: h - 2 - uint16(ah)},
		}
		surface, _ := app.GetCurPage().Draw(pageCtx)
		root.AddChild(1, ah, surface)
	}

	wdgt, ok := cur.(WidgetFooter)
	segs := []Shortcut{
		{Shortcut: "^c", Text: "quit"},
		{Shortcut: "esc", Text: "prev page"},
	}
	if ok {
		segs = append(segs, wdgt.Footer()...)
	}
	footer := NewFooterWdt(app.shared, segs)
	footerSurf, _ := footer.Draw(vxfw.DrawContext{
		Max:        vxfw.Size{Width: w, Height: 2},
		Characters: ctx.Characters,
	})
	root.AddChild(1, int(ctx.Max.Height)-2, footerSurf)

	return root, nil
}

type HeaderWdgt struct {
	shared *SharedModel

	page string
}

func NewHeaderWdt(shrd *SharedModel, page string) *HeaderWdgt {
	return &HeaderWdgt{
		shared: shrd,
		page:   page,
	}
}

func (m *HeaderWdgt) HandleEvent(ev vaxis.Event, phase vxfw.EventPhase) (vxfw.Command, error) {
	return nil, nil
}

func (m *HeaderWdgt) Draw(ctx vxfw.DrawContext) (vxfw.Surface, error) {
	logoTxt := "pico.sh"
	ff := m.shared.PlusFeatureFlag
	if ff != nil && ff.IsValid() {
		logoTxt = "pico+"
	}

	root := vxfw.NewSurface(ctx.Max.Width, ctx.Max.Height, m)
	// header
	wdgt := richtext.New([]vaxis.Segment{
		{Text: " " + logoTxt + " ", Style: vaxis.Style{Background: purp, Foreground: black}},
		{Text: " • " + m.page, Style: vaxis.Style{Foreground: green}},
	})
	surf, _ := wdgt.Draw(ctx)
	root.AddChild(0, 0, surf)

	if m.shared.User != nil {
		user := richtext.New([]vaxis.Segment{
			{Text: "~" + m.shared.User.Name, Style: vaxis.Style{Foreground: cream}},
		})
		surf, _ = user.Draw(ctx)
		root.AddChild(int(ctx.Max.Width)-int(surf.Size.Width)-1, 0, surf)
	}

	return root, nil
}

type Shortcut struct {
	Text     string
	Shortcut string
}

type FooterWdgt struct {
	shared *SharedModel

	cmds []Shortcut
}

func NewFooterWdt(shrd *SharedModel, cmds []Shortcut) *FooterWdgt {
	return &FooterWdgt{
		shared: shrd,
		cmds:   cmds,
	}
}

func (m *FooterWdgt) Draw(ctx vxfw.DrawContext) (vxfw.Surface, error) {
	segs := []vaxis.Segment{}
	for idx, shortcut := range m.cmds {
		segs = append(
			segs,
			vaxis.Segment{Text: shortcut.Shortcut, Style: vaxis.Style{Foreground: fuschia}},
			vaxis.Segment{Text: " " + shortcut.Text},
		)
		if idx < len(m.cmds)-1 {
			segs = append(segs, vaxis.Segment{Text: " • "})
		}
	}
	wdgt := richtext.New(segs)
	return wdgt.Draw(ctx)
}

func initData(shrd *SharedModel) error {
	user, err := FindUser(shrd)
	if err != nil {
		return err
	}
	shrd.User = user

	ff, _ := FindFeatureFlag(shrd, "plus")
	shrd.PlusFeatureFlag = ff

	bff, _ := FindFeatureFlag(shrd, "bouncer")
	shrd.BouncerFeatureFlag = bff

	if shrd.User != nil {
		invitedBy, _ := shrd.Dbpool.FindWhoInvitedUser(user.ID)
		shrd.InvitedBy = invitedBy
	}
	return nil
}

func FindUser(shrd *SharedModel) (*db.User, error) {
	logger := shrd.Logger
	var user *db.User
	usr := shrd.Session.User()

	if shrd.Session.PublicKey() == nil {
		return nil, fmt.Errorf("unable to find public key")
	}

	key := shared.KeyForKeyText(shrd.Session.PublicKey())

	user, err := shrd.Dbpool.FindUserByKey(usr, key)
	if err != nil {
		logger.Error("no user found for public key", "err", err.Error())
		// we only want to throw an error for specific cases
		if errors.Is(err, &db.ErrMultiplePublicKeys{}) {
			return nil, err
		}
		// no user and not error indicates we need to create an account
		return nil, nil
	}

	origUserName := user.Name

	// impersonation
	if strings.HasPrefix(usr, adminPrefix) {
		hasFeature := db.HasFeature(shrd.Dbpool, user.ID, "admin")
		if hasFeature {
			impersonate := strings.TrimPrefix(usr, adminPrefix)
			user, err = shrd.Dbpool.FindUserByName(impersonate)
			if err == nil {
				shrd.Impersonator = origUserName
			}
		}
	}

	return user, nil
}

func FindFeatureFlag(shrd *SharedModel, name string) (*db.FeatureFlag, error) {
	if shrd.User == nil {
		return nil, nil
	}

	ff, err := shrd.Dbpool.FindFeature(shrd.User.ID, name)
	if err != nil {
		return nil, err
	}

	return ff, nil
}

func NewTui(opts vaxis.Options, shrd *SharedModel) error {
	err := initData(shrd)
	if err != nil {
		return err
	}

	app, err := vxfw.NewApp(opts)
	if err != nil {
		return err
	}

	shrd.App = app
	pages := map[string]vxfw.Widget{
		HOME:            NewMenuPage(shrd),
		"pubkeys":       NewPubkeysPage(shrd),
		"add-pubkey":    NewAddPubkeyPage(shrd),
		"invite":        NewAddInvitePage(shrd),
		"tokens":        NewTokensPage(shrd),
		"add-token":     NewAddTokenPage(shrd),
		"signup":        NewSignupPage(shrd),
		"pico+":         NewPlusPage(shrd),
		"logs":          NewLogsPage(shrd),
		"analytics":     NewAnalyticsPage(shrd),
		"chat":          NewChatPage(shrd),
		"tuns":          NewTunsPage(shrd),
		"access-logs":   NewAccessLogsPage(shrd),
		"notifications": NewNotificationsPage(shrd),
		"pages":         NewPagesPage(shrd),
	}
	root := &App{
		shared: shrd,
		pages:  pages,
	}

	// PostEvent has a value receiver, so calling it on app races with Run's
	// writes to app. The copy shares app's event queue.
	poster := *app
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-shrd.Session.Context().Done():
		case <-done:
			return
		}
		// vaxis stops reading input when the client goes away without telling
		// the app, and PostEvent drops events when its queue is full, so keep
		// posting until Run returns.
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			poster.PostEvent(sessionClosed{})
			select {
			case <-done:
				return
			case <-tick.C:
			}
		}
	}()

	return app.Run(root)
}
