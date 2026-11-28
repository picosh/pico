package pssh

import (
	"log/slog"
	"time"

	"github.com/picosh/pico/pkg/db"
)

type ctxLoggerKey struct{}
type ctxUserKey struct{}

type FindUserInterface interface {
	FindUser(string) (*db.User, error)
	FindUserByPubkey(string) (*db.User, error)
}

type GetLoggerInterface interface {
	GetLogger(s *SSHServerConnSession) *slog.Logger
}

func LogMiddleware(getLogger GetLoggerInterface, database FindUserInterface) SSHServerMiddleware {
	return func(sshHandler SSHServerHandler) SSHServerHandler {
		return func(s *SSHServerConnSession) error {
			ct := time.Now()

			logger := GetLogger(s)
			if logger == slog.Default() || logger == s.Logger {
				logger = getLogger.GetLogger(s)

				user := GetUser(s)
				if user == nil {
					perms := s.Permissions().Extensions
					adminID := perms["imp_id"]

					var user *db.User
					var err error
					var found bool

					if adminID == "" {
						pubKey, ok := perms["pubkey"]
						if ok {
							user, err = database.FindUserByPubkey(pubKey)
							found = true
						}
					} else {
						userID, ok := perms["user_id"]
						if ok {
							user, err = database.FindUser(userID)
							found = true
						}
					}

					if found {
						// identity provided by ssh-cert
						identity := perms["identity"]
						if err == nil && user != nil {
							logName, logID := user.Name, user.ID
							if adminID != "" {
								logName, logID = perms["imp_user"], adminID
								logger = logger.With(
									"admin", logName, "adminId", logID,
									"impersonatedUser", user.Name, "impersonatedUserId", user.ID,
								)
							}
							logger = logger.With(
								"user", logName,
								"userId", logID,
								"ip", s.RemoteAddr().String(),
								"identity", identity,
							)

							SetUser(s, user)
						} else {
							logger.Error("`user` not set in permissions", "err", err)
						}
					}
				}

				SetLogger(s, logger)
			}

			pty, _, ok := s.Pty()

			width, height := 0, 0
			term := ""
			if pty != nil {
				term = pty.Term
				width = pty.Window.Width
				height = pty.Window.Height
			}

			logger.Info(
				"connect",
				"sshUser", s.User(),
				"pty", ok,
				"term", term,
				"windowWidth", width,
				"windowHeight", height,
			)

			err := sshHandler(s)
			if err != nil {
				logger.Error("error", "err", err)
			}

			if pty, _, _ = s.Pty(); pty != nil {
				term = pty.Term
				width = pty.Window.Width
				height = pty.Window.Height
			}

			logger.Info(
				"disconnect",
				"sshUser", s.User(),
				"pty", ok,
				"term", term,
				"windowWidth", width,
				"windowHeight", height,
				"duration", time.Since(ct),
				"err", err,
			)

			return err
		}
	}
}

func GetLogger(s *SSHServerConnSession) *slog.Logger {
	logger := slog.Default()
	if s == nil {
		return logger
	}

	logger = s.Logger

	if v, ok := s.Context().Value(ctxLoggerKey{}).(*slog.Logger); ok {
		return v
	}

	return logger
}

func SetLogger(s *SSHServerConnSession, logger *slog.Logger) {
	if s == nil {
		return
	}

	s.SetValue(ctxLoggerKey{}, logger)
}

func GetUser(s *SSHServerConnSession) *db.User {
	if v, ok := s.Context().Value(ctxUserKey{}).(*db.User); ok {
		return v
	}

	return nil
}

func SetUser(s *SSHServerConnSession, user *db.User) {
	if s == nil {
		return
	}

	s.SetValue(ctxUserKey{}, user)
}
