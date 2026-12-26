// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

// User is someone who may sign in. Every user may do everything (one role).
type User struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	Name      string    `gorm:"size:64;uniqueIndex;not null" json:"name"`
	Hash      string    `gorm:"size:255;not null" json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (User) TableName() string { return "labs_users" }

// session is one signed-in browser. Only a hash of its token is kept, so the
// table alone does not let anyone in.
type session struct {
	ID        string `gorm:"primaryKey;size:64"` // SHA-256 of the cookie's token, hex
	UserID    uint   `gorm:"index;not null"`
	CreatedAt time.Time
	SeenAt    time.Time
	ExpiresAt time.Time `gorm:"index"`
}

func (session) TableName() string { return "labs_sessions" }

// SessionTTL is how long a session lasts unused; using it extends it.
const SessionTTL = 30 * 24 * time.Hour

const (
	renewAfter = time.Hour        // extend a session at most this often (one write, not one per request)
	cacheFor   = 30 * time.Second // how long a looked-up session is trusted without the database
)

var (
	ErrUnknownUser = errors.New("no such user")
	validName      = regexp.MustCompile(`^[a-z0-9][a-z0-9._@-]{0,63}$`)
)

// NormalName is a user name as it is kept: trimmed and in lower case.
func NormalName(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// CheckName says what is wrong with a user name, or nil.
func CheckName(name string) error {
	if !validName.MatchString(NormalName(name)) {
		return errors.New("a user name is 1 to 64 letters, digits and . _ @ -, starting with a letter or digit")
	}
	return nil
}

// Store keeps the users and their sessions in the Labs database.
type Store struct {
	DB *gorm.DB

	mu    sync.Mutex
	cache map[string]cached // session id → who, until when
}

type cached struct {
	name  string
	until time.Time
}

// Migrate makes the tables.
func Migrate(db *gorm.DB) error {
	if err := db.AutoMigrate(&User{}, &session{}, &Grant{}, &oauthToken{}); err != nil {
		return fmt.Errorf("migrate users: %w", err)
	}
	return nil
}

// Users lists the users by name.
func (s *Store) Users() ([]User, error) {
	var out []User
	err := s.DB.Order("name").Find(&out).Error
	return out, err
}

// Count is how many users there are.
func (s *Store) Count() (int64, error) {
	var n int64
	err := s.DB.Model(&User{}).Count(&n).Error
	return n, err
}

// SetPassword adds a user, or gives an existing one a new password. A new
// password signs the user out everywhere, and shuts out the apps they connected.
func (s *Store) SetPassword(name, pw string) (created bool, err error) {
	name = NormalName(name)
	if err := CheckName(name); err != nil {
		return false, err
	}
	if err := CheckPassword(pw); err != nil {
		return false, err
	}
	hash, err := Hash(pw)
	if err != nil {
		return false, err
	}
	u, found, err := s.find(name)
	switch {
	case err != nil:
		return false, err
	case !found:
		return true, s.DB.Create(&User{Name: name, Hash: hash}).Error
	}
	if err := s.DB.Model(&u).Update("hash", hash).Error; err != nil {
		return false, err
	}
	return false, s.endSessions(u.ID)
}

// Remove deletes a user, signs them out and shuts out the apps they connected.
func (s *Store) Remove(name string) error {
	u, found, err := s.find(name)
	switch {
	case err != nil:
		return err
	case !found:
		return ErrUnknownUser
	}
	if err := s.endSessions(u.ID); err != nil {
		return err
	}
	return s.DB.Delete(&u).Error
}

// dummy is checked against when the name is unknown, so a wrong name takes as
// long to refuse as a wrong password and does not tell which names exist.
var dummy = sync.OnceValue(func() string { h, _ := Hash("not a password of anyone"); return h })

// Check returns the user a name and password belong to.
func (s *Store) Check(name, pw string) (User, bool) {
	u, found, err := s.find(name)
	if err != nil || !found {
		Verify(pw, dummy())
		return User{}, false
	}
	return u, Verify(pw, u.Hash)
}

// find looks a user up by name (Find, not First: an unknown name is no error to log).
func (s *Store) find(name string) (User, bool, error) {
	var u User
	err := s.DB.Where("name = ?", NormalName(name)).Limit(1).Find(&u).Error
	return u, err == nil && u.ID != 0, err
}

// Open starts a session for a user and returns its token, for the cookie.
func (s *Store) Open(u User) (string, error) {
	raw := make([]byte, 32)
	rand.Read(raw)
	tok := base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now()
	err := s.DB.Create(&session{ID: sessionID(tok), UserID: u.ID, CreatedAt: now, SeenAt: now, ExpiresAt: now.Add(SessionTTL)}).Error
	return tok, err
}

// Session returns the name of whoever a session token belongs to.
func (s *Store) Session(tok string) (string, bool) {
	if tok == "" {
		return "", false
	}
	id, now := sessionID(tok), time.Now()
	s.mu.Lock()
	c, ok := s.cache[id]
	s.mu.Unlock()
	if ok && now.Before(c.until) {
		return c.name, true
	}
	var row struct {
		Name      string
		SeenAt    time.Time
		ExpiresAt time.Time
	}
	err := s.DB.Table("labs_sessions").Select("labs_users.name, labs_sessions.seen_at, labs_sessions.expires_at").
		Joins("JOIN labs_users ON labs_users.id = labs_sessions.user_id").
		Where("labs_sessions.id = ?", id).Limit(1).Find(&row).Error
	if err != nil || row.Name == "" || !now.Before(row.ExpiresAt) {
		s.forget(id)
		return "", false
	}
	if now.Sub(row.SeenAt) > renewAfter {
		s.DB.Model(&session{}).Where("id = ?", id).Updates(map[string]any{"seen_at": now, "expires_at": now.Add(SessionTTL)})
	}
	s.mu.Lock()
	if s.cache == nil {
		s.cache = map[string]cached{}
	}
	s.cache[id] = cached{name: row.Name, until: now.Add(cacheFor)}
	s.mu.Unlock()
	return row.Name, true
}

// Close ends a session (signing out).
func (s *Store) Close(tok string) {
	if tok == "" {
		return
	}
	id := sessionID(tok)
	s.DB.Where("id = ?", id).Delete(&session{})
	s.forget(id)
}

// Purge drops the sessions and the apps' tokens that have run out. Run it now and then.
func (s *Store) Purge() {
	s.DB.Where("expires_at < ?", time.Now()).Delete(&session{})
	s.purgeGrants()
}

func (s *Store) endSessions(user uint) error {
	if err := s.DB.Where("user_id = ?", user).Delete(&session{}).Error; err != nil {
		return err
	}
	if err := endGrants(s.DB, "user_id = ?", user); err != nil {
		return err
	}
	s.mu.Lock()
	s.cache = nil // a few seconds of other users' lookups go to the database again
	s.mu.Unlock()
	return nil
}

func (s *Store) forget(id string) {
	s.mu.Lock()
	delete(s.cache, id)
	s.mu.Unlock()
}

func sessionID(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}
