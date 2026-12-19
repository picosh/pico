package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/shared"
	"go.rockorager.dev/vaxis"
	"go.rockorager.dev/vaxis/vxfw"
	"go.rockorager.dev/vaxis/vxfw/button"
	"go.rockorager.dev/vaxis/vxfw/list"
	"go.rockorager.dev/vaxis/vxfw/richtext"
	"go.rockorager.dev/vaxis/vxfw/text"
	"golang.org/x/crypto/ssh"
)

type PubkeysPage struct {
	shared *SharedModel
	list   list.Dynamic

	keys          []*db.PublicKey
	err           error
	pendingDelete *db.PublicKey
}

func NewPubkeysPage(shrd *SharedModel) *PubkeysPage {
	m := &PubkeysPage{
		shared: shrd,
	}
	m.list = list.Dynamic{DrawCursor: true, Builder: m.getWidget, Gap: 1}
	return m
}

type FetchPubkeys struct{}

func (m *PubkeysPage) Footer() []Shortcut {
	return []Shortcut{
		{Shortcut: "j/k", Text: "choose"},
		{Shortcut: "x", Text: "delete"},
		{Shortcut: "c", Text: "create"},
	}
}

func (m *PubkeysPage) fetchKeys() error {
	keys, err := m.shared.Dbpool.FindKeysByUser(m.shared.User)
	if err != nil {
		return err

	}
	m.keys = keys
	m.list.SetCursor(min(m.list.Cursor(), uint(max(0, len(keys)-1))))
	return nil
}

func (m *PubkeysPage) HandleEvent(ev vaxis.Event, phase vxfw.EventPhase) (vxfw.Command, error) {
	switch msg := ev.(type) {
	case PageIn:
		m.pendingDelete = nil
		m.err = m.fetchKeys()
		return vxfw.FocusWidgetCmd(&m.list), nil
	case PageOut:
		m.pendingDelete = nil
	case vaxis.Key:
		if msg.EventType == vaxis.EventRelease {
			return nil, nil
		}
		if msg.Matches('c') {
			m.shared.App.PostEvent(Navigate{To: "add-pubkey"})
		}
		if msg.Matches('x') {
			m.pendingDelete = nil
			if len(m.keys) < 2 {
				m.err = fmt.Errorf("cannot delete last key")
			} else if int(m.list.Cursor()) < len(m.keys) {
				m.pendingDelete = m.keys[m.list.Cursor()]
			}
			return vxfw.RedrawCmd{}, nil
		}
		if msg.Matches('y') {
			if m.pendingDelete != nil {
				id := m.pendingDelete.ID
				m.pendingDelete = nil
				err := m.shared.Dbpool.RemoveKeys([]string{id})
				if err != nil {
					m.err = err
					return vxfw.RedrawCmd{}, nil
				}
				m.err = m.fetchKeys()
				return vxfw.RedrawCmd{}, nil
			}
		}
		if msg.Matches('n') {
			m.pendingDelete = nil
			return vxfw.RedrawCmd{}, nil
		}
	}

	return nil, nil
}

func (m *PubkeysPage) getWidget(i uint, cursor uint) vxfw.Widget {
	if int(i) >= len(m.keys) {
		return nil
	}

	style := vaxis.Style{Foreground: grey}
	isSelected := i == cursor
	if isSelected {
		style = vaxis.Style{Foreground: fuschia}
	}

	pubkey := m.keys[i]
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pubkey.Key))
	if err != nil {
		m.shared.Logger.Error("parse pubkey", "err", err)
		return nil
	}

	keyStr := pubkey.Key[0:25] + "..." + pubkey.Key[len(pubkey.Key)-15:]

	txt := richtext.New([]vaxis.Segment{
		{Text: "Name: ", Style: style},
		{Text: pubkey.Name + "\n"},

		{Text: "Key: ", Style: style},
		{Text: keyStr + "\n"},

		{Text: "Sha: ", Style: style},
		{Text: ssh.FingerprintSHA256(key) + "\n"},

		{Text: "Created: ", Style: style},
		{Text: pubkey.CreatedAt.Format(time.DateOnly)},
	})

	return txt
}

func (m *PubkeysPage) Draw(ctx vxfw.DrawContext) (vxfw.Surface, error) {
	w := ctx.Max.Width
	h := ctx.Max.Height
	root := vxfw.NewSurface(w, h, m)
	ah := 0

	info := text.New("Pubkeys are SSH public keys which grant access to your pico account.  You can have many pubkeys associated with your account and they all have the same level of access. You cannot delete all pubkeys since it will revoke all access to the account.  We also support SSH certificate pubkeys which enables better access control: https://pico.sh/access-control")
	brd := NewBorder(info)
	brd.Label = "desc"
	brdSurf, _ := brd.Draw(ctx)
	root.AddChild(0, ah, brdSurf)
	ah += int(brdSurf.Size.Height)

	header := text.New(fmt.Sprintf("%d pubkeys\n\n", len(m.keys)))
	headerSurf, _ := header.Draw(ctx)
	root.AddChild(0, ah, headerSurf)
	ah += int(headerSurf.Size.Height)

	footerHeight := 3
	listSurf, _ := m.list.Draw(createDrawCtx(ctx, int(ctx.Max.Height)-ah-footerHeight))
	root.AddChild(0, ah, listSurf)

	segs := []vaxis.Segment{}
	if m.pendingDelete != nil {
		label := m.pendingDelete.ID
		if key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(m.pendingDelete.Key)); err == nil {
			label = ssh.FingerprintSHA256(key)
		}
		segs = append(segs, vaxis.Segment{
			Text:  fmt.Sprintf("delete key %s? y/n\n", label),
			Style: vaxis.Style{Foreground: red},
		})
	}
	if m.err != nil {
		segs = append(segs, vaxis.Segment{
			Text:  m.err.Error() + "\n",
			Style: vaxis.Style{Foreground: red},
		})
	}
	segs = append(segs, vaxis.Segment{Text: "\n"})

	footer := richtext.New(segs)
	footerSurf, _ := footer.Draw(ctx)
	root.AddChild(0, int(h)-footerHeight, footerSurf)

	return root, nil
}

type AddKeyPage struct {
	shared *SharedModel

	err   error
	focus string
	input *TextInput
	name  *TextInput
	btn   *button.Button

	// parsed is the pasted key once it parses, shown so it can be checked.
	parsed ssh.PublicKey
	// nameEdited stops a later paste from replacing a name the user typed.
	nameEdited bool
}

func NewAddPubkeyPage(shrd *SharedModel) *AddKeyPage {
	m := &AddKeyPage{
		shared: shrd,

		input: NewTextInput("public key"),
		name:  NewTextInput("name"),
	}
	m.btn = button.New("ADD", m.submit)
	m.btn.Style = button.StyleSet{
		Default: vaxis.Style{Background: grey},
		Focus:   vaxis.Style{Background: oj, Foreground: black},
	}
	m.input.input.OnChange = m.keyChanged
	m.name.input.OnChange = func(string) (vxfw.Command, error) {
		m.nameEdited = true
		return nil, nil
	}
	return m
}

func (m *AddKeyPage) Footer() []Shortcut {
	return []Shortcut{
		{Shortcut: "tab", Text: "focus"},
		{Shortcut: "shift+click", Text: "select text"},
		{Shortcut: "enter", Text: "add public key"},
	}
}

func (m *AddKeyPage) keyChanged(value string) (vxfw.Command, error) {
	pk, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(value))
	if err != nil {
		m.parsed = nil
		return nil, nil
	}
	m.parsed = pk
	if !m.nameEdited {
		m.name.SetValue(comment)
	}
	return nil, nil
}

func (m *AddKeyPage) CaptureEvent(ev vaxis.Event) (vxfw.Command, error) {
	switch msg := ev.(type) {
	case vaxis.Key:
		// A pasted key often ends in a newline, which shouldn't submit it.
		if msg.EventType == vaxis.EventPaste && msg.Matches(vaxis.KeyEnter) {
			return vxfw.ConsumeAndRedraw(), nil
		}
		if msg.EventType != vaxis.EventRelease && msg.Matches(vaxis.KeyEnter) {
			return m.submit()
		}
	}
	return nil, nil
}

func (m *AddKeyPage) submit() (vxfw.Command, error) {
	m.err = m.addPubkey(m.input.GetValue(), m.name.GetValue())
	if m.err != nil {
		return vxfw.ConsumeAndRedraw(), nil
	}
	m.shared.App.PostEvent(Navigate{To: "pubkeys"})
	return vxfw.ConsumeAndRedraw(), nil
}

func (m *AddKeyPage) setFocus(focus string) (vxfw.Command, error) {
	m.focus = focus
	cmds := vxfw.BatchCmd{}
	for _, input := range []*TextInput{m.input, m.name} {
		var cmd vxfw.Command
		if (input == m.input && focus == "input") || (input == m.name && focus == "name") {
			cmd, _ = input.FocusIn()
		} else {
			cmd, _ = input.FocusOut()
		}
		cmds = append(cmds, cmd)
	}
	if focus == "button" {
		cmds = append(cmds, vxfw.FocusWidgetCmd(m.btn))
	}
	return cmds, nil
}

func (m *AddKeyPage) HandleEvent(ev vaxis.Event, phase vxfw.EventPhase) (vxfw.Command, error) {
	switch msg := ev.(type) {
	case PageIn:
		m.err = nil
		m.parsed = nil
		m.nameEdited = false
		m.input.Reset()
		m.name.Reset()
		return m.setFocus("input")
	case vaxis.Key:
		order := []string{"input", "name", "button"}
		step := 0
		if msg.Matches(vaxis.KeyTab) {
			step = 1
		} else if msg.Matches(vaxis.KeyTab, vaxis.ModShift) {
			step = len(order) - 1
		}
		if step > 0 {
			i := (slices.Index(order, m.focus) + step) % len(order)
			cmd, err := m.setFocus(order[i])
			return vxfw.BatchCmd{cmd, vxfw.ConsumeEventCmd{}}, err
		}
	}

	return nil, nil
}

func (m *AddKeyPage) addPubkey(pubkey, name string) error {
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pubkey))
	if err != nil {
		return err
	}

	key := shared.KeyForKeyText(pk)

	return m.shared.Dbpool.InsertPublicKey(
		m.shared.User.ID, key, strings.TrimSpace(name),
	)
}

func (m *AddKeyPage) Draw(ctx vxfw.DrawContext) (vxfw.Surface, error) {
	w := ctx.Max.Width
	h := ctx.Max.Height
	root := vxfw.NewSurface(w, h, m)
	ah := 0

	header := text.New("Enter a new public key. You can typically grab an SSH pubkey in the `.ssh` folder: cat ~/.ssh/id_ed25519.pub.  You can include the comment as well.")
	headerSurf, _ := header.Draw(ctx)
	root.AddChild(0, ah, headerSurf)
	ah += int(headerSurf.Size.Height) + 1

	inputSurf, _ := m.input.Draw(ctx)
	root.AddChild(0, ah, inputSurf)
	ah += int(inputSurf.Size.Height)

	nameSurf, _ := m.name.Draw(ctx)
	root.AddChild(0, ah, nameSurf)
	ah += int(nameSurf.Size.Height)

	if m.parsed != nil {
		preview := richtext.New([]vaxis.Segment{
			{Text: m.parsed.Type() + " ", Style: vaxis.Style{Foreground: grey}},
			{Text: ssh.FingerprintSHA256(m.parsed), Style: vaxis.Style{Foreground: green}},
		})
		previewSurf, _ := preview.Draw(createDrawCtx(ctx, 1))
		root.AddChild(0, ah, previewSurf)
	}
	ah += 2

	btnSurf, _ := m.btn.Draw(vxfw.DrawContext{
		Characters: ctx.Characters,
		Max:        vxfw.Size{Width: 5, Height: 1},
	})
	root.AddChild(0, ah, btnSurf)
	ah += int(btnSurf.Size.Height) + 1

	if m.err != nil {
		e := richtext.New([]vaxis.Segment{
			{
				Text:  m.err.Error(),
				Style: vaxis.Style{Foreground: red},
			},
		})
		errSurf, _ := e.Draw(createDrawCtx(ctx, 1))
		root.AddChild(0, ah, errSurf)
	}

	return root, nil
}
