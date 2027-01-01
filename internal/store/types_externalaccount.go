package store

import "hash/fnv"

// ExternalAccountKind names one kind of external account a principal signs in
// to: a calendar grant, the external SMTP submission of an identity, or an
// IMAP import (re #607).
type ExternalAccountKind string

// ExternalAccountKind values.
const (
	ExternalAccountCalendar ExternalAccountKind = "calendar"
	ExternalAccountSMTP     ExternalAccountKind = "smtp"
	ExternalAccountIMAP     ExternalAccountKind = "imap"
)

// ExternalAccountRef identifies one external account. ID is the calendar
// provider, the identity id or the IMAP import account id. PrincipalID is
// part of the key of a calendar grant; for the other kinds the owner is read
// from the account's row.
type ExternalAccountRef struct {
	Kind        ExternalAccountKind
	PrincipalID PrincipalID
	ID          string
}

// ChangeEntityID is the EntityID of the EntityKindExternalAccount change that
// records the transition of this account to refused: a 63-bit hash of kind and
// ID. Such a row has Op ChangeOpCreated and a ProducedAt equal to the
// account's RefusedSince; every other EntityKindExternalAccount row has Op
// ChangeOpUpdated and EntityID 0.
func (r ExternalAccountRef) ChangeEntityID() uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(string(r.Kind) + "/" + r.ID))
	return h.Sum64() >> 1
}
