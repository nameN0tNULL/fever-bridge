package database

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// Credentials stores only authentication verifiers, never the plaintext
// administrator password, Fever API key, or RSS bearer token.
type Credentials struct {
	AdminUsername string
	AdminHash     string
	FeverUsername string
	FeverHash     string
	RSSHash       string
}

func validUsername(s string) bool {
	return s != "" && len(s) <= 64 && utf8.ValidString(s) &&
		strings.IndexFunc(s, func(r rune) bool { return r == ':' || unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func equalSecret(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(digest(a)), []byte(digest(b))) == 1
}

func NewCredentials(adminUser, adminPass, feverUser, feverPass, rssToken string) (*Credentials, error) {
	if !validUsername(adminUser) || !validUsername(feverUser) {
		return nil, fmt.Errorf("username must be 1–64 bytes without whitespace, colon or control characters")
	}
	if len(adminPass) < 12 || len(adminPass) > 72 || len(feverPass) < 12 || len(feverPass) > 128 {
		return nil, fmt.Errorf("use passwords of at least 12 bytes (administrator maximum 72 bytes)")
	}
	if adminPass == feverPass {
		return nil, fmt.Errorf("administrator and Fever passwords must be different")
	}
	if len(rssToken) < 24 || len(rssToken) > 128 || strings.IndexFunc(rssToken, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) >= 0 {
		return nil, fmt.Errorf("RSS token must be 24–128 URL-safe characters")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("create administrator verifier: %w", err)
	}
	key := md5.Sum([]byte(feverUser + ":" + feverPass))
	return &Credentials{
		AdminUsername: adminUser, AdminHash: string(hash),
		FeverUsername: feverUser, FeverHash: digest(hex.EncodeToString(key[:])),
		RSSHash: digest(rssToken),
	}, nil
}

func (c *Credentials) ValidAdmin(user, pass string) bool {
	return c != nil && len(pass) <= 72 && equalSecret(user, c.AdminUsername) &&
		bcrypt.CompareHashAndPassword([]byte(c.AdminHash), []byte(pass)) == nil
}
func (c *Credentials) ValidFever(key string) bool {
	return c != nil && equalSecret(digest(key), c.FeverHash)
}
func (c *Credentials) ValidRSS(token string) bool {
	return c != nil && equalSecret(digest(token), c.RSSHash)
}

func (s *Store) LoadCredentials(ctx context.Context) (*Credentials, error) {
	if !s.Enabled() {
		return nil, fmt.Errorf("PostgreSQL is required for initialization")
	}
	c := &Credentials{}
	err := s.db.QueryRowContext(ctx, `SELECT admin_username, admin_hash, fever_username, fever_hash, rss_hash
		FROM feverbridge_credentials WHERE id=1`).Scan(&c.AdminUsername, &c.AdminHash, &c.FeverUsername, &c.FeverHash, &c.RSSHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// InitializeCredentials atomically claims the singleton setup record. The
// unique constraint prevents repeat initialization across processes.
func (s *Store) InitializeCredentials(ctx context.Context, c *Credentials) (bool, error) {
	if !s.Enabled() || c == nil {
		return false, fmt.Errorf("PostgreSQL and credentials are required")
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO feverbridge_credentials
		(id,admin_username,admin_hash,fever_username,fever_hash,rss_hash)
		VALUES(1,$1,$2,$3,$4,$5) ON CONFLICT (id) DO NOTHING`,
		c.AdminUsername, c.AdminHash, c.FeverUsername, c.FeverHash, c.RSSHash)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
