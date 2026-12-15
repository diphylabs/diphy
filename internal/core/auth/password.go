// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
)

// Passwords are kept as PBKDF2-SHA256 with a random salt (Go's standard library,
// so no extra module), at the iterations OWASP recommends. The stored form names
// the scheme and the iterations, so either can change without breaking old ones.
const (
	scheme     = "pbkdf2-sha256"
	iterations = 600_000
	saltLen    = 16
	keyLen     = 32

	MinPassword = 8
	maxPassword = 256
)

var b64 = base64.RawStdEncoding

// CheckPassword says what is wrong with a new password, or nil.
func CheckPassword(pw string) error {
	switch {
	case len(pw) < MinPassword:
		return errors.New("the password needs at least " + strconv.Itoa(MinPassword) + " characters")
	case len(pw) > maxPassword:
		return errors.New("the password is longer than " + strconv.Itoa(maxPassword) + " characters")
	}
	return nil
}

// Hash returns the stored form of a password: "pbkdf2-sha256$iterations$salt$key".
func Hash(pw string) (string, error) {
	salt := make([]byte, saltLen)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pw, salt, iterations, keyLen)
	if err != nil {
		return "", err
	}
	return scheme + "$" + strconv.Itoa(iterations) + "$" + b64.EncodeToString(salt) + "$" + b64.EncodeToString(key), nil
}

// Verify reports whether a password matches its stored form.
func Verify(pw, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != scheme {
		return false
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil || n < 1 {
		return false
	}
	salt, err1 := b64.DecodeString(parts[2])
	key, err2 := b64.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(key) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, n, len(key))
	return err == nil && subtle.ConstantTimeCompare(got, key) == 1
}
