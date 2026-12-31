package assistantaccess

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	MaxTTL    = 90 * 24 * time.Hour
	scopeRead = "finance:read"
	prefix    = "dgv1."
)

var (
	ErrInvalidToken      = errors.New("invalid integration credential")
	ErrInsufficientScope = errors.New("insufficient integration scope")
)

// Metadata deliberately omits owner UUIDs (UI credentials) and secret material.
type Metadata struct {
	ID        uuid.UUID  `json:"id"`
	Scope     string     `json:"scope"`
	IssuedAt  time.Time  `json:"issued_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at"`
}

// Issue requires an existing owner checked by the local operator's command.
// Only the caller of a successful INSERT receives the plaintext.
func (s *Store) Issue(ctx context.Context, ownerID, datasetID uuid.UUID, now time.Time, ttl time.Duration) (string, error) {
	if ownerID == uuid.Nil || datasetID == uuid.Nil || ttl <= 0 || ttl > MaxTTL {
		return "", errors.New("invalid credential parameters")
	}
	if err := s.checkFile(); err != nil {
		return "", err
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return "", err
	}
	var secret [32]byte
	rand.Read(secret[:])
	token := prefix + id.String() + "." + base64.RawURLEncoding.EncodeToString(secret[:])
	digest := sha256.Sum256([]byte(token))
	_, err = s.db.ExecContext(ctx, `INSERT INTO tokens(id,digest,dataset_id,owner_id,scope,issued_ns,expires_ns) VALUES(?,?,?,?,?,?,?)`, id, digest[:], datasetID, ownerID, scopeRead, now.UnixNano(), now.Add(ttl).UnixNano())
	if err != nil {
		return "", err
	}
	return token, nil
}

// The public ID selects one record. It is never sufficient for access.
func parseID(token string) (uuid.UUID, error) {
	if len(token) != len(prefix)+36+1+43 || !strings.HasPrefix(token, prefix) {
		return uuid.Nil, ErrInvalidToken
	}
	raw, encoded, ok := strings.Cut(token[len(prefix):], ".")
	id, err := uuid.Parse(raw)
	if !ok || err != nil || id == uuid.Nil || id.String() != raw || len(encoded) != 43 {
		return uuid.Nil, ErrInvalidToken
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(encoded); err != nil {
		return uuid.Nil, ErrInvalidToken
	}
	return id, nil
}

func (s *Store) Authenticate(ctx context.Context, token string, datasetID uuid.UUID, now time.Time) (uuid.UUID, uuid.UUID, error) {
	id, err := parseID(token)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	if err := s.checkFile(); err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	var digest []byte
	var owner, dataset uuid.UUID
	var scope string
	var issued, expires int64
	var revoked sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT digest,dataset_id,owner_id,scope,issued_ns,expires_ns,revoked_ns FROM tokens WHERE id=?`, id).Scan(&digest, &dataset, &owner, &scope, &issued, &expires, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, uuid.Nil, ErrInvalidToken
	}
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	hash := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(hash[:], digest) != 1 || datasetID == uuid.Nil || datasetID != dataset || owner == uuid.Nil || revoked.Valid || now.Before(time.Unix(0, issued)) || !now.Before(time.Unix(0, expires)) {
		return uuid.Nil, uuid.Nil, ErrInvalidToken
	}
	if scope != scopeRead {
		return uuid.Nil, uuid.Nil, ErrInsufficientScope
	}
	return owner, id, nil
}

func (s *Store) List(ctx context.Context, datasetID uuid.UUID) ([]Metadata, error) {
	if err := s.checkFile(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,scope,issued_ns,expires_ns,revoked_ns FROM tokens WHERE dataset_id=? ORDER BY issued_ns,id`, datasetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Metadata{}
	for rows.Next() {
		var m Metadata
		var issued, expires int64
		var revoked sql.NullInt64
		if err := rows.Scan(&m.ID, &m.Scope, &issued, &expires, &revoked); err != nil {
			return nil, err
		}
		m.IssuedAt = time.Unix(0, issued).UTC()
		m.ExpiresAt = time.Unix(0, expires).UTC()
		if revoked.Valid {
			at := time.Unix(0, revoked.Int64).UTC()
			m.RevokedAt = &at
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) Revoke(ctx context.Context, datasetID, tokenID uuid.UUID, now time.Time) error {
	if err := s.checkFile(); err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE tokens SET revoked_ns=coalesce(revoked_ns,?) WHERE dataset_id=? AND id=?`, now.UnixNano(), datasetID, tokenID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return errors.New("credential not found")
	}
	return nil
}
