package tui

import (
	"strings"

	"go.rockorager.dev/vaxis"
	"go.rockorager.dev/vaxis/vxfw"
)

// TextField is a single-line input that scrolls to keep the cursor visible.
// It leaves enter to the page so a failed submit keeps what was typed.
type TextField struct {
	Value    string
	Style    vaxis.Style
	OnChange func(string) (vxfw.Command, error)

	cursor int
	offset int
}

func NewTextField() *TextField {
	return &TextField{}
}

func (tf *TextField) Reset() {
	tf.Value = ""
	tf.cursor = 0
	tf.offset = 0
}

// SetValue replaces the value and moves the cursor to its end.
func (tf *TextField) SetValue(value string) {
	tf.Value = value
	tf.cursor = len(vaxis.Characters(value))
	tf.offset = 0
}

func (tf *TextField) HandleEvent(ev vaxis.Event, ph vxfw.EventPhase) (vxfw.Command, error) {
	switch ev := ev.(type) {
	case vaxis.Key:
		if ev.EventType == vaxis.EventRelease {
			return nil, nil
		}
		chars := vaxis.Characters(tf.Value)
		tf.cursor = min(tf.cursor, len(chars))
		if len(ev.Text) > 0 && ev.Modifiers&(vaxis.ModCtrl|vaxis.ModAlt|vaxis.ModSuper) == 0 {
			return tf.edit(chars[:tf.cursor], ev.Text, chars[tf.cursor:], len(vaxis.Characters(ev.Text)))
		}
		switch {
		case ev.Matches('a', vaxis.ModCtrl) || ev.Matches(vaxis.KeyHome):
			return tf.moveTo(0, len(chars)), nil
		case ev.Matches('e', vaxis.ModCtrl) || ev.Matches(vaxis.KeyEnd):
			return tf.moveTo(len(chars), len(chars)), nil
		case ev.Matches('f', vaxis.ModCtrl) || ev.Matches(vaxis.KeyRight):
			return tf.moveTo(tf.cursor+1, len(chars)), nil
		case ev.Matches('b', vaxis.ModCtrl) || ev.Matches(vaxis.KeyLeft):
			return tf.moveTo(tf.cursor-1, len(chars)), nil
		case ev.Matches('d', vaxis.ModCtrl) || ev.Matches(vaxis.KeyDelete):
			if tf.cursor == len(chars) {
				return nil, nil
			}
			return tf.edit(chars[:tf.cursor], "", chars[tf.cursor+1:], 0)
		case ev.Matches('h', vaxis.ModCtrl) || ev.Matches(vaxis.KeyBackspace):
			if tf.cursor == 0 {
				return nil, nil
			}
			return tf.edit(chars[:tf.cursor-1], "", chars[tf.cursor:], -1)
		case ev.Matches('k', vaxis.ModCtrl):
			if tf.cursor == len(chars) {
				return nil, nil
			}
			return tf.edit(chars[:tf.cursor], "", nil, 0)
		case ev.Matches('u', vaxis.ModCtrl):
			if tf.cursor == 0 {
				return nil, nil
			}
			return tf.edit(nil, "", chars[tf.cursor:], -tf.cursor)
		}
	}
	return nil, nil
}

func (tf *TextField) moveTo(i, n int) vxfw.Command {
	i = max(0, min(i, n))
	if i == tf.cursor {
		return nil
	}
	tf.cursor = i
	return vxfw.ConsumeAndRedraw()
}

func (tf *TextField) edit(before []vaxis.Character, insert string, after []vaxis.Character, move int) (vxfw.Command, error) {
	var b strings.Builder
	for _, c := range before {
		b.WriteString(c.Grapheme)
	}
	b.WriteString(insert)
	for _, c := range after {
		b.WriteString(c.Grapheme)
	}
	tf.Value = b.String()
	tf.cursor = max(0, tf.cursor+move)
	cmd := vxfw.ConsumeAndRedraw()
	if tf.OnChange == nil {
		return cmd, nil
	}
	cmd2, err := tf.OnChange(tf.Value)
	if err != nil {
		return nil, err
	}
	return vxfw.BatchCmd{cmd, cmd2}, nil
}

func (tf *TextField) Draw(ctx vxfw.DrawContext) (vxfw.Surface, error) {
	if ctx.Max.Width == 0 || ctx.Max.Height == 0 {
		return vxfw.Surface{}, nil
	}
	s := vxfw.NewSurface(ctx.Max.Width, 1, tf)
	chars := ctx.Characters(tf.Value)
	tf.cursor = min(tf.cursor, len(chars))
	tf.offset = visibleOffset(chars, tf.cursor, tf.offset, int(ctx.Max.Width))

	s.Cursor = &vxfw.CursorState{Shape: vaxis.CursorBlock}
	col := 0
	for i := tf.offset; i < len(chars); i++ {
		if i == tf.cursor {
			s.Cursor.Col = uint16(col)
		}
		if col+chars[i].Width > int(ctx.Max.Width) {
			break
		}
		s.WriteCell(uint16(col), 0, vaxis.Cell{Character: chars[i], Style: tf.Style})
		col += chars[i].Width
	}
	if tf.cursor == len(chars) {
		s.Cursor.Col = uint16(min(col, int(ctx.Max.Width)-1))
	}
	return s, nil
}

// visibleOffset returns the first character to draw so the cursor fits in
// width columns, scrolling as little as possible from the previous offset.
func visibleOffset(chars []vaxis.Character, cursor, offset, width int) int {
	span := func(from, to int) int {
		w := 0
		for _, c := range chars[from:to] {
			w += c.Width
		}
		return w
	}
	// The cursor takes a cell of its own when it sits past the last character.
	cursorCell := 0
	if cursor == len(chars) {
		cursorCell = 1
	}
	offset = min(offset, cursor)
	for offset < cursor && span(offset, min(cursor+1, len(chars)))+cursorCell > width {
		offset++
	}
	for offset > 0 && span(offset-1, len(chars))+cursorCell <= width {
		offset--
	}
	return offset
}
