package tui

import (
	"go.rockorager.dev/vaxis"
	"go.rockorager.dev/vaxis/vxfw"
	"go.rockorager.dev/vaxis/vxfw/text"
)

type TextInput struct {
	input *TextField
	label string
	focus bool
}

func (m *TextInput) GetValue() string {
	return m.input.Value
}

func (m *TextInput) Reset() {
	m.input.Reset()
}

func (m *TextInput) SetValue(value string) {
	m.input.SetValue(value)
}

func NewTextInput(label string) *TextInput {
	input := NewTextField()
	return &TextInput{
		label: label,
		input: input,
	}
}

func (m *TextInput) FocusIn() (vxfw.Command, error) {
	m.focus = true
	return vxfw.FocusWidgetCmd(m.input), nil
}

func (m *TextInput) FocusOut() (vxfw.Command, error) {
	m.focus = false
	return vxfw.RedrawCmd{}, nil
}

func (m *TextInput) Focused() bool {
	return m.focus
}

func (m *TextInput) HandleEvent(ev vaxis.Event, phase vxfw.EventPhase) (vxfw.Command, error) {
	return nil, nil
}

func (m *TextInput) Draw(ctx vxfw.DrawContext) (vxfw.Surface, error) {
	txt := text.New("> ")
	if m.focus {
		txt.Style = vaxis.Style{Foreground: oj}
	} else {
		txt.Style = vaxis.Style{Foreground: purp}
	}
	txtSurf, _ := txt.Draw(ctx)
	// Leave room for the border on both sides and the prompt.
	inputCtx := ctx
	inputCtx.Max.Width = max(ctx.Max.Width, 2+txtSurf.Size.Width+1) - 2 - txtSurf.Size.Width
	inputSurf, _ := m.input.Draw(inputCtx)
	stack := NewGroupStack([]vxfw.Surface{
		txtSurf,
		inputSurf,
	})
	stack.Direction = "horizontal"
	brd := NewBorder(stack)
	brd.Label = m.label
	if m.focus {
		brd.Style = vaxis.Style{Foreground: oj}
	} else {
		brd.Style = vaxis.Style{Foreground: purp}
	}
	surf, _ := brd.Draw(ctx)
	return surf, nil
}
