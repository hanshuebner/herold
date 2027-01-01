package store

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
