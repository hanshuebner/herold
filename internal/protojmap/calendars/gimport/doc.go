// Package gimport mirrors the calendars of an external calendar account
// (Google) into Herold calendars (issue #594). One worker runs per active
// calendar grant: the first read of a calendar is a full one, later reads
// follow the provider's sync token.
//
// Imported calendars carry store.Calendar.Import and are read-only for
// protocol clients. Events Herold itself wrote to the provider
// (calendar_event_links) and events whose iCalUID matches an event in one of
// the principal's own calendars stay out of the import, so each appointment
// appears once.
package gimport
