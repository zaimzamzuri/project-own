package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
)

// API tokens look like own_<id>_<secret>. Only a SHA-256 of the secret is
// stored; the secret is shown once when the token is made. The secret has 256
// bits of randomness, so a fast hash is safe here (unlike passwords).

const tokenPrefix = "own_"

// NewToken returns the full token to show once, its id, and the hash to store.
func NewToken() (full, id, hash string) {
	id = RandomID()
	secret := RandomString(32)
	return tokenPrefix + id + "_" + secret, id, HashSecret(secret)
}

// HashSecret hashes a token or session secret for storage.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// ParseToken splits a full token into its id and secret.
func ParseToken(full string) (id, secret string, err error) {
	if !strings.HasPrefix(full, tokenPrefix) {
		return "", "", errors.New("not an OWN token")
	}
	rest := strings.TrimPrefix(full, tokenPrefix)
	i := strings.IndexByte(rest, '_')
	if i <= 0 || i == len(rest)-1 {
		return "", "", errors.New("malformed token")
	}
	return rest[:i], rest[i+1:], nil
}

// SameHash compares two stored hashes in constant time.
func SameHash(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
