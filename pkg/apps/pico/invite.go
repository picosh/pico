package pico

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/picosh/pico/pkg/db"
)

const inviteUsage = "invite <username> [--write]"

func (c *Cmd) inviteArgs(args []string) (string, error) {
	flags := flag.NewFlagSet("invite", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&c.Write, "write", false, "apply changes")

	var usernames []string
	for len(args) > 0 {
		if err := flags.Parse(args); err != nil {
			return "", fmt.Errorf("%w, usage: %s", err, inviteUsage)
		}
		if args = flags.Args(); len(args) > 0 {
			if name := strings.TrimSpace(args[0]); name != "" {
				usernames = append(usernames, name)
			}
			args = args[1:]
		}
	}

	if len(usernames) != 1 {
		return "", fmt.Errorf("must provide one username, usage: %s", inviteUsage)
	}
	return usernames[0], nil
}

func (c *Cmd) canInvite() (bool, error) {
	if db.HasFeature(c.Dbpool, c.User.ID, "plus") {
		return true, nil
	}
	return c.Dbpool.HasActiveInvite(c.User.ID)
}

func (c *Cmd) invite(args []string) error {
	if err := c.Scopes.CheckFull("inviting users"); err != nil {
		return err
	}

	username, err := c.inviteArgs(args)
	if err != nil {
		return err
	}

	canInvite, err := c.canInvite()
	if err != nil {
		return err
	}
	if !canInvite {
		return fmt.Errorf("must have valid pico+ membership or an active invite from someone")
	}

	user, err := c.Dbpool.FindUserByName(username)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("pico user not found")
	}
	if err != nil {
		return err
	}

	if !c.Write {
		if _, err := c.Dbpool.FindWhoInvitedUser(user.ID); err == nil {
			return fmt.Errorf("user has already been invited")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		c.output(fmt.Sprintf("inviting %s (grants pgs, prose and pastes access)", user.Name))
		c.notice()
		return nil
	}

	if err := c.Dbpool.InviteUser(c.User.ID, user.ID); err != nil {
		return err
	}

	c.Log.Info("invited user", "invitee", user.Name, "inviteeId", user.ID)
	c.output(fmt.Sprintf("invited %s (granted pgs, prose and pastes access)", user.Name))
	return nil
}
