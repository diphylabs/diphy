// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OAuth, for the apps people connect to Labs over MCP: Labs is its own authorization
// server, so it works with no internet and no account elsewhere. Someone signed in agrees
// to a Grant; the app gets a code for it, trades the code for an access and a refresh
// token, and trades each refresh token for the next pair. As with sessions, only hashes
// of codes and tokens are kept. A token opens the MCP endpoint and nothing else.

// Client is an app that may ask for access. Labs keeps no list of them: the client's id
// is this, signed (RFC 7591, stateless registration), so registering, which anyone who
// reaches the station may do, stores nothing.
type Client struct {
	Name         string   `json:"n"`
	RedirectURIs []string `json:"r"`
}

// Grant is one app someone let in, and what they agreed it may read.
type Grant struct {
	ID        uint       `gorm:"primaryKey" json:"id"`
	UserID    uint       `gorm:"index;not null" json:"-"`
	Client    string     `gorm:"size:64;not null" json:"-"` // SHA-256 of the client's id, hex
	App       string     `gorm:"size:100;not null" json:"app"`
	Returns   string     `gorm:"size:255;not null" json:"returns"` // the host the app was sent back to
	Scope     string     `gorm:"size:255;not null" json:"scope"`   // space-separated
	Connected bool       `gorm:"not null;default:false" json:"-"`  // the app came for its tokens
	CreatedAt time.Time  `json:"created_at"`
	UsedAt    *time.Time `json:"used_at"`
	User      string     `gorm:"-:migration;->" json:"user"` // the name of who let it in
}

func (Grant) TableName() string { return "labs_oauth_grants" }

// Scopes are what the grant lets the app read.
func (g Grant) Scopes() []string { return strings.Fields(g.Scope) }

// oauthToken is a code, an access token or a refresh token of a grant. A used code or
// refresh token is kept until it runs out: coming back, it means somebody copied it.
type oauthToken struct {
	ID        string `gorm:"primaryKey;size:64"` // SHA-256 of the token, hex
	GrantID   uint   `gorm:"index;not null"`
	Kind      string `gorm:"size:8;not null"` // code | access | refresh
	Challenge string `gorm:"size:64"`         // a code's PKCE challenge (S256)
	Redirect  string `gorm:"size:500"`        // the redirect URI a code was sent to
	ExpiresAt time.Time
	UsedAt    *time.Time
}

func (oauthToken) TableName() string { return "labs_oauth_tokens" }

const (
	CodeTTL    = time.Minute
	AccessTTL  = time.Hour
	RefreshTTL = SessionTTL // each refresh starts it anew
	// reuseGrace: an app that never got the answer to a refresh may ask again this long.
	reuseGrace = 30 * time.Second
)

// ErrGrant: a code or a refresh token that is unknown, used, run out or not this client's.
var ErrGrant = errors.New("the code or token is not valid, or no longer")

// Tokens is what an app gets for a code or a refresh token.
type Tokens struct {
	Access, Refresh, Scope string
}

// clientKey signs client ids. It comes from the station's token, so a new one makes every
// app register again.
func clientKey() []byte {
	m := hmac.New(sha256.New, []byte(Token()))
	m.Write([]byte("diphy oauth client id"))
	return m.Sum(nil)
}

func signClient(body string) string {
	m := hmac.New(sha256.New, clientKey())
	m.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// ClientID is the id of a client: the client itself, signed.
func ClientID(c Client) string {
	raw, _ := json.Marshal(c)
	body := base64.RawURLEncoding.EncodeToString(raw)
	return body + "." + signClient(body)
}

// ReadClient returns the client an id stands for, when this station signed it.
func ReadClient(id string) (Client, bool) {
	var c Client
	body, sig, ok := strings.Cut(id, ".")
	if !ok || Token() == "" || !hmac.Equal([]byte(sig), []byte(signClient(body))) {
		return c, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || json.Unmarshal(raw, &c) != nil || len(c.RedirectURIs) == 0 {
		return Client{}, false
	}
	return c, true
}

func newToken() string {
	raw := make([]byte, 32)
	rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Allow records that a user lets an app in, and returns the code the app trades for its
// tokens. challenge is the app's PKCE challenge and redirect where the code is sent.
func (s *Store) Allow(user string, g Grant, clientID, challenge, redirect string) (code string, err error) {
	u, found, err := s.find(user)
	switch {
	case err != nil:
		return "", err
	case !found:
		return "", ErrUnknownUser
	}
	code = newToken()
	g.ID, g.UserID, g.Client, g.Connected, g.CreatedAt = 0, u.ID, sessionID(clientID), false, time.Now()
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("User").Create(&g).Error; err != nil {
			return err
		}
		return tx.Create(&oauthToken{ID: sessionID(code), GrantID: g.ID, Kind: "code", Challenge: challenge, Redirect: redirect,
			ExpiresAt: time.Now().Add(CodeTTL)}).Error
	})
	return code, err
}

// Redeem trades a code for the first tokens of its grant.
func (s *Store) Redeem(code, clientID, redirect, verifier string) (Tokens, error) {
	return s.trade("code", code, clientID, func(t oauthToken) bool {
		sum := sha256.Sum256([]byte(verifier))
		return t.Redirect == redirect && hmac.Equal([]byte(t.Challenge), []byte(base64.RawURLEncoding.EncodeToString(sum[:])))
	})
}

// Refresh trades a refresh token for the next pair.
func (s *Store) Refresh(token, clientID string) (Tokens, error) {
	return s.trade("refresh", token, clientID, func(oauthToken) bool { return true })
}

// trade uses up a code or a refresh token and makes the next pair. One that was used
// before was copied, by whoever asks now or whoever asked first: the grant ends (except
// for a refresh repeated at once, by an app that missed the answer).
func (s *Store) trade(kind, token, clientID string, fits func(oauthToken) bool) (out Tokens, err error) {
	now, copied := time.Now(), false
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		var t oauthToken
		// Locked: two askers with the same token come one after the other.
		q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND kind = ?", sessionID(token), kind).Limit(1).Find(&t)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 || !now.Before(t.ExpiresAt) {
			return ErrGrant
		}
		var g Grant
		if q := tx.Omit("User").Where("id = ? AND client = ?", t.GrantID, sessionID(clientID)).Limit(1).Find(&g); q.Error != nil {
			return q.Error
		} else if q.RowsAffected == 0 || !fits(t) {
			return ErrGrant
		}
		if t.UsedAt != nil && (kind == "code" || now.Sub(*t.UsedAt) > reuseGrace) {
			copied = true
			return endGrants(tx, "id = ?", g.ID)
		}
		if t.UsedAt == nil {
			if err := tx.Model(&t).Update("used_at", now).Error; err != nil {
				return err
			}
		}
		out = Tokens{Access: newToken(), Refresh: newToken(), Scope: g.Scope}
		if err := tx.Create(&[]oauthToken{
			{ID: sessionID(out.Access), GrantID: g.ID, Kind: "access", ExpiresAt: now.Add(AccessTTL)},
			{ID: sessionID(out.Refresh), GrantID: g.ID, Kind: "refresh", ExpiresAt: now.Add(RefreshTTL)},
		}).Error; err != nil {
			return err
		}
		return tx.Model(&g).Update("connected", true).Error
	})
	if err != nil {
		return Tokens{}, err
	}
	if copied {
		return Tokens{}, ErrGrant
	}
	return out, nil
}

// Access returns the grant an access token belongs to, and when the token runs out.
func (s *Store) Access(token string) (Grant, time.Time, error) {
	var row struct {
		Grant
		Until time.Time
	}
	now := time.Now()
	err := s.DB.Table("labs_oauth_tokens t").Joins("JOIN labs_oauth_grants g ON g.id = t.grant_id JOIN labs_users u ON u.id = g.user_id").
		Select("g.*, u.name AS user, t.expires_at AS until").
		Where("t.id = ? AND t.kind = 'access' AND t.expires_at > ?", sessionID(token), now).Limit(1).Scan(&row).Error
	if err != nil {
		return Grant{}, time.Time{}, err
	}
	if row.Grant.ID == 0 {
		return Grant{}, time.Time{}, ErrGrant
	}
	if row.UsedAt == nil || now.Sub(*row.UsedAt) > time.Minute { // one write a minute, not one per call
		s.DB.Model(&Grant{}).Where("id = ?", row.Grant.ID).Update("used_at", now)
	}
	return row.Grant, row.Until, nil
}

// Grants lists the apps let in, the latest first.
func (s *Store) Grants() ([]Grant, error) {
	out := []Grant{}
	err := s.DB.Table("labs_oauth_grants g").Joins("JOIN labs_users u ON u.id = g.user_id").
		Select("g.*, u.name AS user").Where("g.connected").Order("g.id DESC").Scan(&out).Error
	return out, err
}

// EndGrant shuts an app out: its tokens stop working at once.
func (s *Store) EndGrant(id uint) error { return endGrants(s.DB, "id = ?", id) }

// EndToken ends the grant an access or refresh token belongs to, as the app asks when
// someone disconnects it there (RFC 7009).
func (s *Store) EndToken(token, clientID string) error {
	return endGrants(s.DB, "client = ? AND id IN (SELECT grant_id FROM labs_oauth_tokens WHERE id = ? AND kind <> 'code')", sessionID(clientID), sessionID(token))
}

func endGrants(db *gorm.DB, where string, args ...any) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var ids []uint
		if err := tx.Model(&Grant{}).Where(where, args...).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
			return err
		}
		if err := tx.Where("grant_id IN ?", ids).Delete(&oauthToken{}).Error; err != nil {
			return err
		}
		return tx.Where("id IN ?", ids).Delete(&Grant{}).Error
	})
}

// purgeGrants drops the codes and tokens that have run out, and the grants left without any.
func (s *Store) purgeGrants() {
	s.DB.Where("expires_at < ?", time.Now()).Delete(&oauthToken{})
	s.DB.Where("id NOT IN (SELECT grant_id FROM labs_oauth_tokens) AND created_at < ?", time.Now().Add(-CodeTTL)).Delete(&Grant{})
}
