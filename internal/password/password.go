// Package password hashes the local administrator's password: PBKDF2 with
// HMAC-SHA512, 210,000 iterations, a 16-byte salt, in a PHC-style string
// ($pbkdf2-sha512$i=210000$<salt>$<hash>, unpadded base64). The same
// parameters as Toft's built-in administrator.
package password

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// MinLength is the shortest password accepted (NIST SP 800-63B: length,
	// no composition rules).
	MinLength  = 8
	iterations = 210_000
	keyLen     = 64
	prefix     = "$pbkdf2-sha512$"
)

var b64 = base64.RawStdEncoding

// Hash returns the stored form of pw.
func Hash(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	k, err := pbkdf2.Key(sha512.New, pw, salt, iterations, keyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%si=%d$%s$%s", prefix, iterations, b64.EncodeToString(salt), b64.EncodeToString(k)), nil
}

// Verify says whether pw is the password stored as h. A malformed h
// verifies nothing.
func Verify(h, pw string) bool {
	rest, ok := strings.CutPrefix(h, prefix)
	if !ok {
		return false
	}
	parts := strings.Split(rest, "$")
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "i=") {
		return false
	}
	n, err := strconv.Atoi(parts[0][2:])
	if err != nil || n < 1 || n > 10_000_000 {
		return false
	}
	salt, err1 := b64.DecodeString(parts[1])
	want, err2 := b64.DecodeString(parts[2])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha512.New, pw, salt, n, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// Generate is a fresh 24-character password from an unambiguous alphabet.
func Generate() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	// Bytes past the last whole multiple of the alphabet are dropped, so
	// every character is equally likely.
	limit := byte(256 / len(alphabet) * len(alphabet))
	out := make([]byte, 0, 24)
	buf := make([]byte, 32)
	for len(out) < 24 {
		if _, err := rand.Read(buf); err != nil {
			panic(err)
		}
		for _, c := range buf {
			if c < limit && len(out) < 24 {
				out = append(out, alphabet[int(c)%len(alphabet)])
			}
		}
	}
	return string(out)
}

// Check is the policy a chosen password meets.
func Check(pw string) error {
	if len([]rune(pw)) < MinLength {
		return errors.New("a password is at least " + strconv.Itoa(MinLength) + " characters")
	}
	return nil
}
