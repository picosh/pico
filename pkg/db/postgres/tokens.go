package postgres

import (
	"crypto/sha256"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/picosh/pico/pkg/db"
)

func (me *PsqlDB) FindUserByToken(token string) (*db.User, error) {
	return FindUserByToken(me.Db, token)
}

func FindUserByToken(conn *sqlx.DB, token string) (*db.User, error) {
	hash := sha256.Sum256([]byte(token))
	user := &db.User{}
	err := conn.Get(user, `
	SELECT app_users.id, app_users.name, app_users.created_at
	FROM app_users
	JOIN tokens ON tokens.user_id = app_users.id
	WHERE tokens.token_hash = $1 AND tokens.expires_at > NOW()`, hash[:])
	if err != nil {
		return nil, err
	}
	return user, nil
}

func (me *PsqlDB) InsertToken(userID, name string) (string, error) {
	_, token, err := insertToken(me.Db, userID, name, nil)
	return token, err
}

func (me *PsqlDB) InsertTemporaryToken(userID, name string, expiresAt time.Time) (string, string, error) {
	return insertToken(me.Db, userID, name, &expiresAt)
}

func insertToken(conn queryRower, userID, name string, expiresAt *time.Time) (string, string, error) {
	token := uuid.NewString()
	hash := sha256.Sum256([]byte(token))
	var id string
	err := conn.QueryRow(`
	INSERT INTO tokens (user_id, name, token_hash, expires_at)
	VALUES ($1, $2, $3, COALESCE($4::timestamptz, '2100-01-01 00:00:00+00'))
	RETURNING id`, userID, name, hash[:], expiresAt).Scan(&id)
	if err != nil {
		return "", "", err
	}
	return id, token, nil
}

func (me *PsqlDB) RemoveToken(tokenID string) error {
	_, err := me.Db.Exec(`DELETE FROM tokens WHERE id = $1`, tokenID)
	return err
}

func (me *PsqlDB) FindTokensByUser(userID string) ([]*db.Token, error) {
	var tokens []*db.Token
	err := me.Db.Select(&tokens, `SELECT id, user_id, name, created_at, expires_at FROM tokens WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	return tokens, nil
}
