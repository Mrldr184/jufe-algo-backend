package app

// Password hashing and one-time temporary passwords (ADR-017).

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"

	"github.com/alexedwards/argon2id"
)

// Argon2Params are the ADR-017 hard parameters: m=64MiB, t=3, p=2, salt 16B,
// key 32B. They must not be taken from argon2id.DefaultParams (t differs).
var Argon2Params = &argon2id.Params{
	Memory:      64 * 1024,
	Iterations:  3,
	Parallelism: 2,
	SaltLength:  16,
	KeyLength:   32,
}

// PasswordHasher turns a plaintext password into a PHC string.
type PasswordHasher interface {
	Hash(password string) (string, error)
}

// Argon2idHasher is the production hasher (ADR-017).
type Argon2idHasher struct{}

// Hash implements PasswordHasher.
func (Argon2idHasher) Hash(password string) (string, error) {
	hash, err := argon2id.CreateHash(password, Argon2Params)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return hash, nil
}

// TemporaryPasswordBytes is the entropy of an admin-issued one-time password.
// 16 bytes -> 22 base64url chars, comfortably above the 10-char policy.
const TemporaryPasswordBytes = 16

// GenerateTemporaryPassword returns a one-time password that is shown exactly
// once to the administrator and never stored in plaintext.
func GenerateTemporaryPassword() (string, error) {
	raw := make([]byte, TemporaryPasswordBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate temporary password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// constantTimeEqualHex compares two hex digests without leaking timing.
func constantTimeEqualHex(left, right string) bool {
	if len(left) != len(right) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

// Invite code hashing (08 §2.3: SHA-256 + random salt stored in system_configs).
//
// Storage contract for ops.system_configs key "register.invite_code.teacher":
//
//	{"salt": "<hex random bytes>", "hash": "<hex sha256(saltBytes || code)>"}
//
// The salt is hex text in config; verification decodes it before hashing so the
// digest covers raw bytes, not the hex string.
func HashInviteCode(saltHex, code string) (string, error) {
	salt, err := hex.DecodeString(saltHex)
	if err != nil {
		return "", fmt.Errorf("invite salt is not hex: %w", err)
	}
	digest := sha256.New()
	digest.Write(salt)
	digest.Write([]byte(code))
	return hex.EncodeToString(digest.Sum(nil)), nil
}
