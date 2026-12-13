package domain

import "time"

// AccessToken is a personal access token: a bearer credential for one user in
// one tenant. Only the SHA-256 Hash of the secret is stored; the secret is
// shown once, at creation. Prefix is the start of the secret, kept so people
// can tell their tokens apart. LastUsedAt is nil until the token is first
// used. Scope limits where the token may write; it can only narrow what the
// owner's role and scope allow.
type AccessToken struct {
	ID         string
	TenantID   string
	UserID     string
	Name       string
	Prefix     string
	Hash       [32]byte
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastUsedAt *time.Time
	Scope      TokenScope
}

// TokenScope limits the data a token may write. An empty list places no limit
// of that kind; a token with both lists empty is unrestricted. A write must
// satisfy every non-empty list: its measure is listed and its org unit is
// listed or sits below a listed one.
type TokenScope struct {
	MeasureKeys []string
	OrgUnitIDs  []string
}

// Limited reports whether the scope restricts anything.
func (s TokenScope) Limited() bool { return len(s.MeasureKeys) > 0 || len(s.OrgUnitIDs) > 0 }
