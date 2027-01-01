package store

import "time"

// Calendar provider names (issue #574).
const (
	// CalendarProviderGoogle is the Google Calendar provider.
	CalendarProviderGoogle = "google"
)

// Calendar grant statuses (issue #574).
const (
	// CalendarGrantStatusActive marks a grant whose refresh token is
	// believed valid.
	CalendarGrantStatusActive = "active"
	// CalendarGrantStatusNeedsConsent marks a grant the provider rejected;
	// the principal must run the consent flow again.
	CalendarGrantStatusNeedsConsent = "needs-consent"
)

// CalendarOAuthClient is the admin-configured OAuth client for one
// external calendar provider. One row per Provider. ClientSecretSealed is
// the internal/secrets ciphertext; the store treats it as opaque bytes.
// CreatedAt and UpdatedAt are assigned by the store.
type CalendarOAuthClient struct {
	Provider           string
	ClientID           string
	ClientSecretSealed []byte
	AuthURL            string
	TokenURL           string
	RevokeURL          string
	Scope              string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// CalendarGrant is one principal's grant to an external calendar
// provider. Keyed by (PrincipalID, Provider). RefreshTokenSealed is the
// internal/secrets ciphertext, opaque to the store. ConnectedAt is set
// each time the grant is upserted; UpdatedAt on every change.
type CalendarGrant struct {
	PrincipalID        PrincipalID
	Provider           string
	RefreshTokenSealed []byte
	Status             string // CalendarGrantStatusActive | CalendarGrantStatusNeedsConsent
	Scope              string
	// AccountEmail is the provider account's address, read from the ID
	// token at consent. Empty means the grant predates the address and
	// needs consent again.
	AccountEmail string
	// LastError is the user-facing message of the last import failure
	// that concerns the grant as a whole (token renewal, calendar list).
	// Empty means none.
	LastError   string
	ConnectedAt time.Time
	UpdatedAt   time.Time
	// RefusedSince is when the provider began refusing the grant; zero
	// otherwise. Read-only: written by SetExternalAccountRefused.
	RefusedSince time.Time
}

// CalendarEventLink maps an iCalendar UID to the provider's event id for
// one principal, with the last synced SEQUENCE. Keyed by (PrincipalID,
// Provider, ICalUID). UpdatedAt is assigned by the store.
type CalendarEventLink struct {
	PrincipalID   PrincipalID
	Provider      string
	ICalUID       string
	RemoteEventID string
	Sequence      int
	// ResponseStatus is the owner's answer carried to the provider
	// ("accepted" or "tentative"); empty means no answer was given.
	ResponseStatus string
	UpdatedAt      time.Time
}
