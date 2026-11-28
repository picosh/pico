package tui

import (
	"github.com/picosh/pico/pkg/shared"
)

type SenpaiCmd struct {
	Shared *SharedModel
}

func (m *SenpaiCmd) Run() error {
	return shared.RunSenpai(m.Shared.Session, m.Shared.Dbpool, m.Shared.User)
}
