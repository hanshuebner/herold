package storetest

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// testIMAPImport_CreateGetRoundtrip verifies that CreateIMAPImportAccount
// followed by GetIMAPImportAccount returns a byte-identical record.
func testIMAPImport_CreateGetRoundtrip(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-cg@example.com")

	floorDate := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	create := store.IMAPImportAccountCreate{
		PrincipalID:       p.ID,
		AccountName:       "My Gmail",
		Host:              "imap.gmail.com",
		Port:              993,
		TLSMode:           store.IMAPImportTLSModeImplicit,
		Username:          "user@gmail.com",
		AuthMethod:        store.IMAPImportAuthMethodAppPassword,
		BackfillFloorDate: &floorDate,
		CredentialCT:      []byte("v1:sealed-app-password"),
		State:             store.IMAPImportAccountStateEnabled,
		DeletePropagates:  true,
	}
	acc, err := s.Meta().CreateIMAPImportAccount(ctx, create)
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}
	if acc.ID == "" {
		t.Fatal("CreateIMAPImportAccount: returned empty ID")
	}
	if acc.PrincipalID != p.ID {
		t.Errorf("PrincipalID = %d; want %d", acc.PrincipalID, p.ID)
	}
	if acc.AccountName != "My Gmail" {
		t.Errorf("AccountName = %q; want My Gmail", acc.AccountName)
	}
	if acc.Host != "imap.gmail.com" {
		t.Errorf("Host = %q; want imap.gmail.com", acc.Host)
	}
	if acc.Port != 993 {
		t.Errorf("Port = %d; want 993", acc.Port)
	}
	if acc.TLSMode != store.IMAPImportTLSModeImplicit {
		t.Errorf("TLSMode = %q; want implicit", acc.TLSMode)
	}
	if acc.AuthMethod != store.IMAPImportAuthMethodAppPassword {
		t.Errorf("AuthMethod = %q; want app_password", acc.AuthMethod)
	}
	if !bytes.Equal(acc.CredentialCT, create.CredentialCT) {
		t.Errorf("CredentialCT mismatch")
	}
	if acc.BackfillFloorDate == nil || !acc.BackfillFloorDate.Equal(floorDate) {
		t.Errorf("BackfillFloorDate = %v; want %v", acc.BackfillFloorDate, floorDate)
	}
	if acc.State != store.IMAPImportAccountStateEnabled {
		t.Errorf("State = %q; want enabled", acc.State)
	}
	if !acc.DeletePropagates {
		t.Error("DeletePropagates = false; want true")
	}
	if acc.CreatedAt.IsZero() {
		t.Error("CreatedAt is zero")
	}

	// Round-trip via Get.
	got, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	if got.ID != acc.ID {
		t.Errorf("Get ID = %q; want %q", got.ID, acc.ID)
	}
	if !bytes.Equal(got.CredentialCT, create.CredentialCT) {
		t.Error("Get CredentialCT mismatch")
	}
}

// testIMAPImport_ListByPrincipal verifies that accounts are listed in
// ascending created_at order and scoped to the owning principal.
func testIMAPImport_ListByPrincipal(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p1 := mustInsertPrincipal(t, s, "imap-list1@example.com")
	p2 := mustInsertPrincipal(t, s, "imap-list2@example.com")

	make := func(pid store.PrincipalID, name string) store.IMAPImportAccount {
		t.Helper()
		acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
			PrincipalID:      pid,
			AccountName:      name,
			Host:             "imap.example.com",
			Port:             993,
			TLSMode:          store.IMAPImportTLSModeImplicit,
			Username:         "user",
			AuthMethod:       store.IMAPImportAuthMethodPassword,
			CredentialCT:     []byte("v1:pw"),
			State:            store.IMAPImportAccountStateEnabled,
			DeletePropagates: true,
		})
		if err != nil {
			t.Fatalf("CreateIMAPImportAccount %s: %v", name, err)
		}
		return acc
	}

	a1 := make(p1.ID, "Account A")
	a2 := make(p1.ID, "Account B")
	_ = make(p2.ID, "Account C") // different principal, must not appear

	list, err := s.Meta().ListIMAPImportAccountsByPrincipal(ctx, p1.ID)
	if err != nil {
		t.Fatalf("ListIMAPImportAccountsByPrincipal: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d accounts; want 2", len(list))
	}
	if list[0].ID != a1.ID {
		t.Errorf("list[0].ID = %q; want %q", list[0].ID, a1.ID)
	}
	if list[1].ID != a2.ID {
		t.Errorf("list[1].ID = %q; want %q", list[1].ID, a2.ID)
	}
}

// testIMAPImport_ListEnabled verifies that ListEnabledIMAPImportAccounts
// returns accounts that need a running worker — "enabled" and (for cutover
// resume, REQ-IMAP-IMP-94) "migrating" — and excludes "disabled", "errored",
// and the terminal "migrated".
func testIMAPImport_ListEnabled(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-enabled@example.com")

	make := func(name string, state store.IMAPImportAccountState) store.IMAPImportAccount {
		t.Helper()
		acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
			PrincipalID:      p.ID,
			AccountName:      name,
			Host:             "imap.example.com",
			Port:             993,
			TLSMode:          store.IMAPImportTLSModeImplicit,
			Username:         "user",
			AuthMethod:       store.IMAPImportAuthMethodPassword,
			CredentialCT:     []byte("v1:pw"),
			State:            state,
			DeletePropagates: true,
		})
		if err != nil {
			t.Fatalf("CreateIMAPImportAccount %s: %v", name, err)
		}
		return acc
	}

	enabled := make("Enabled", store.IMAPImportAccountStateEnabled)
	migrating := make("Migrating", store.IMAPImportAccountStateMigrating)
	_ = make("Disabled", store.IMAPImportAccountStateDisabled)
	_ = make("Errored", store.IMAPImportAccountStateErrored)
	migrated := make("Migrated", store.IMAPImportAccountStateMigrated)

	list, err := s.Meta().ListEnabledIMAPImportAccounts(ctx)
	if err != nil {
		t.Fatalf("ListEnabledIMAPImportAccounts: %v", err)
	}
	// There may be accounts from other subtests, but we can check ours appears.
	var foundEnabled, foundMigrating bool
	for _, a := range list {
		switch a.ID {
		case enabled.ID:
			foundEnabled = true
		case migrating.ID:
			foundMigrating = true
		case migrated.ID:
			t.Errorf("migrated account %q must not be returned by ListEnabledIMAPImportAccounts", a.ID)
		}
		switch a.State {
		case store.IMAPImportAccountStateEnabled, store.IMAPImportAccountStateMigrating:
			// expected
		default:
			t.Errorf("account %q has state %q; want enabled or migrating", a.ID, a.State)
		}
	}
	if !foundEnabled {
		t.Errorf("enabled account %q not found in ListEnabledIMAPImportAccounts", enabled.ID)
	}
	if !foundMigrating {
		t.Errorf("migrating account %q not found in ListEnabledIMAPImportAccounts", migrating.ID)
	}
}

// testIMAPImport_Update verifies that UpdateIMAPImportAccount replaces
// mutable fields and re-validates the credential.
func testIMAPImport_Update(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-update@example.com")

	acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID:      p.ID,
		AccountName:      "Before",
		Host:             "imap.old.com",
		Port:             143,
		TLSMode:          store.IMAPImportTLSModeSTARTTLS,
		Username:         "olduser",
		AuthMethod:       store.IMAPImportAuthMethodPassword,
		CredentialCT:     []byte("v1:old-pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: false,
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}

	updated, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID:               acc.ID,
		PrincipalID:      p.ID,
		AccountName:      "After",
		Host:             "imap.new.com",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "newuser",
		AuthMethod:       store.IMAPImportAuthMethodAppPassword,
		CredentialCT:     []byte("v1:new-pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
	})
	if err != nil {
		t.Fatalf("UpdateIMAPImportAccount: %v", err)
	}
	if updated.AccountName != "After" {
		t.Errorf("AccountName = %q; want After", updated.AccountName)
	}
	if updated.Host != "imap.new.com" {
		t.Errorf("Host = %q; want imap.new.com", updated.Host)
	}
	if updated.Port != 993 {
		t.Errorf("Port = %d; want 993", updated.Port)
	}
	if updated.TLSMode != store.IMAPImportTLSModeImplicit {
		t.Errorf("TLSMode = %q; want implicit", updated.TLSMode)
	}
	if !bytes.Equal(updated.CredentialCT, []byte("v1:new-pw")) {
		t.Error("CredentialCT not updated")
	}
	if !updated.DeletePropagates {
		t.Error("DeletePropagates = false; want true")
	}
}

// testIMAPImport_Delete verifies that DeleteIMAPImportAccount removes
// the account row and cascades to child rows.
func testIMAPImport_Delete(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-del@example.com")

	acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID:      p.ID,
		AccountName:      "ToDelete",
		Host:             "imap.example.com",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "user",
		AuthMethod:       store.IMAPImportAuthMethodPassword,
		CredentialCT:     []byte("v1:pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}

	// Insert child rows to verify cascade.
	if err := s.Meta().SetIMAPImportFolderMap(ctx, acc.ID, []store.IMAPImportFolderMapEntry{
		{AccountID: acc.ID, UpstreamFolder: "INBOX", HeroldMailboxName: "INBOX"},
	}); err != nil {
		t.Fatalf("SetIMAPImportFolderMap: %v", err)
	}
	if err := s.Meta().UpsertIMAPImportFolderCursor(ctx, store.IMAPImportFolderCursor{
		AccountID:      acc.ID,
		UpstreamFolder: "INBOX",
		UIDValidity:    42,
		UIDNext:        100,
	}); err != nil {
		t.Fatalf("UpsertIMAPImportFolderCursor: %v", err)
	}
	if err := s.Meta().UpsertIMAPImportMessageState(ctx, store.IMAPImportMessageState{
		AccountID:       acc.ID,
		UpstreamFolder:  "INBOX",
		UpstreamUID:     1,
		HeroldMessageID: 999,
		HeroldMailboxID: 1,
		LastSyncedFlags: store.IMAPImportFlagSeen,
	}); err != nil {
		t.Fatalf("UpsertIMAPImportMessageState: %v", err)
	}

	// Delete the account.
	if err := s.Meta().DeleteIMAPImportAccount(ctx, p.ID, acc.ID); err != nil {
		t.Fatalf("DeleteIMAPImportAccount: %v", err)
	}

	// Account row is gone.
	_, err = s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetIMAPImportAccount after delete: want ErrNotFound, got %v", err)
	}

	// Folder map is gone (cascade).
	fm, err := s.Meta().GetIMAPImportFolderMap(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportFolderMap after delete: %v", err)
	}
	if len(fm) != 0 {
		t.Errorf("folder_map rows remain after cascade: %d", len(fm))
	}

	// Folder cursor is gone.
	_, found, err := s.Meta().GetIMAPImportFolderCursor(ctx, acc.ID, "INBOX")
	if err != nil {
		t.Fatalf("GetIMAPImportFolderCursor after delete: %v", err)
	}
	if found {
		t.Error("folder_cursor row remains after cascade")
	}

	// Message state is gone.
	_, found, err = s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 1)
	if err != nil {
		t.Fatalf("GetIMAPImportMessageState after delete: %v", err)
	}
	if found {
		t.Error("message_state row remains after cascade")
	}

	// Second delete returns ErrNotFound.
	if err := s.Meta().DeleteIMAPImportAccount(ctx, p.ID, acc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second delete: want ErrNotFound, got %v", err)
	}
}

// testIMAPImport_IdentityScope verifies the per-identity re-scope (decision
// 10, REQ-IMAP-IMP-01/02): an account carries its owning IdentityID, the
// store enforces 0-or-1 account per identity, and deleting the owning
// Identity cascades to the import config.
func testIMAPImport_IdentityScope(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-ident@example.com")

	identID := "imap-ident-1"
	if err := s.Meta().InsertJMAPIdentity(ctx, store.JMAPIdentity{
		ID: identID, PrincipalID: p.ID, Email: "alice@external.test", MayDelete: true,
	}); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}

	acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		IdentityID:       identID,
		PrincipalID:      p.ID,
		AccountName:      "External",
		Host:             "imap.external.test",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "alice",
		AuthMethod:       store.IMAPImportAuthMethodAppPassword,
		CredentialCT:     []byte("v1:pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}
	if acc.IdentityID != identID {
		t.Errorf("IdentityID = %q; want %q", acc.IdentityID, identID)
	}

	// Round-trip carries identity_id.
	got, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	if got.IdentityID != identID {
		t.Errorf("Get IdentityID = %q; want %q", got.IdentityID, identID)
	}

	// 0-or-1 per identity: a second account on the same identity conflicts.
	_, err = s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		IdentityID:       identID,
		PrincipalID:      p.ID,
		AccountName:      "Second",
		Host:             "imap.external.test",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "alice",
		AuthMethod:       store.IMAPImportAuthMethodAppPassword,
		CredentialCT:     []byte("v1:pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Errorf("second account on same identity: want ErrConflict, got %v", err)
	}

	// A different identity on the same principal is allowed.
	identID2 := "imap-ident-2"
	if err := s.Meta().InsertJMAPIdentity(ctx, store.JMAPIdentity{
		ID: identID2, PrincipalID: p.ID, Email: "bob@external.test", MayDelete: true,
	}); err != nil {
		t.Fatalf("InsertJMAPIdentity 2: %v", err)
	}
	acc2, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		IdentityID:       identID2,
		PrincipalID:      p.ID,
		AccountName:      "Other",
		Host:             "imap.external.test",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "bob",
		AuthMethod:       store.IMAPImportAuthMethodAppPassword,
		CredentialCT:     []byte("v1:pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount (second identity): %v", err)
	}

	// Deleting the owning Identity cascades to its import config.
	if err := s.Meta().DeleteJMAPIdentity(ctx, identID); err != nil {
		t.Fatalf("DeleteJMAPIdentity: %v", err)
	}
	if _, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("after identity delete: want account gone (ErrNotFound), got %v", err)
	}
	// The other identity's account is untouched.
	if _, err := s.Meta().GetIMAPImportAccount(ctx, acc2.ID); err != nil {
		t.Errorf("unrelated account removed by cascade: %v", err)
	}
}

// blobHashes returns the distinct blob hashes referenced by the principal's
// messages — a proxy for blob refcounts (refcounted per messages row).
func blobHashes(t *testing.T, s store.Store, pid store.PrincipalID) []string {
	t.Helper()
	hs, err := s.Meta().ListPrincipalBlobHashes(ctxT(t), pid)
	if err != nil {
		t.Fatalf("ListPrincipalBlobHashes: %v", err)
	}
	return hs
}

func containsStr(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// testIMAPImport_ProvenanceAndRemoval exercises the provenance-label
// removal flow (REQ-IMAP-IMP-100..105): keep leaves everything, purge of a
// single-source message destroys it (decrementing the blob refcount), and
// purge of a message shared with a second import account removes only this
// account's provenance label and keeps the message.
func testIMAPImport_ProvenanceAndRemoval(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-prov@example.com")
	inbox := mustInsertMailbox(t, s, p.ID, "INBOX")

	// insertMsg inserts a message into INBOX and returns its id and blob hash.
	insertMsg := func(body string) (store.MessageID, string) {
		t.Helper()
		ref := putBlob(t, s, body)
		if _, _, err := s.Meta().InsertMessage(ctx,
			store.Message{PrincipalID: p.ID, Blob: ref, Size: ref.Size},
			[]store.MessageMailbox{{MailboxID: inbox.ID}}); err != nil {
			t.Fatalf("InsertMessage: %v", err)
		}
		m, err := s.Meta().GetMessageByBlobHash(ctx, p.ID, ref.Hash)
		if err != nil {
			t.Fatalf("GetMessageByBlobHash: %v", err)
		}
		return m.ID, ref.Hash
	}
	addLabel := func(msgID store.MessageID, mbID store.MailboxID) {
		t.Helper()
		if _, _, err := s.Meta().AddMessageToMailbox(ctx, msgID, mbID); err != nil {
			t.Fatalf("AddMessageToMailbox: %v", err)
		}
	}
	recordState := func(accID string, msgID store.MessageID, uid uint32) {
		t.Helper()
		if err := s.Meta().UpsertIMAPImportMessageState(ctx, store.IMAPImportMessageState{
			AccountID: accID, UpstreamFolder: "INBOX", UpstreamUID: uid,
			HeroldMessageID: msgID, HeroldMailboxID: inbox.ID,
		}); err != nil {
			t.Fatalf("UpsertIMAPImportMessageState: %v", err)
		}
	}
	mkAccount := func(name string, provName string) store.IMAPImportAccount {
		t.Helper()
		acc := mustCreateIMAPImportAccount(t, s, p.ID, name)
		prov := mustInsertMailbox(t, s, p.ID, provName)
		if err := s.Meta().SetIMAPImportProvenanceMailbox(ctx, acc.ID, prov.ID); err != nil {
			t.Fatalf("SetIMAPImportProvenanceMailbox: %v", err)
		}
		acc.ProvenanceMailboxID = prov.ID
		return acc
	}
	memberCount := func(msgID store.MessageID) int {
		t.Helper()
		m, err := s.Meta().GetMessage(ctx, msgID)
		if err != nil {
			t.Fatalf("GetMessage: %v", err)
		}
		return len(m.Mailboxes)
	}
	isMember := func(msgID store.MessageID, mbID store.MailboxID) bool {
		t.Helper()
		m, err := s.Meta().GetMessage(ctx, msgID)
		if err != nil {
			t.Fatalf("GetMessage: %v", err)
		}
		for _, mm := range m.Mailboxes {
			if mm.MailboxID == mbID {
				return true
			}
		}
		return false
	}

	// -- KEEP: removal with delete_imported_mail=false leaves everything. --
	keepAcc := mkAccount("Keep", "Label Keep")
	keepMsg, _ := insertMsg("keep-body-unique")
	addLabel(keepMsg, keepAcc.ProvenanceMailboxID)
	recordState(keepAcc.ID, keepMsg, 1)

	res, err := store.RemoveIMAPImportAccount(ctx, s, p.ID, keepAcc.ID, false)
	if err != nil {
		t.Fatalf("RemoveIMAPImportAccount (keep): %v", err)
	}
	if res.MessagesDestroyed != 0 || res.LabelsDetached != 0 {
		t.Errorf("keep result = %+v; want zero", res)
	}
	if _, err := s.Meta().GetIMAPImportAccount(ctx, keepAcc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("keep: account should be gone, got %v", err)
	}
	if _, err := s.Meta().GetMessage(ctx, keepMsg); err != nil {
		t.Errorf("keep: message should survive, got %v", err)
	}
	if !isMember(keepMsg, keepAcc.ProvenanceMailboxID) {
		t.Error("keep: provenance label should be retained as an ordinary label")
	}

	// -- PURGE single-source: destroy the message + decrement blob refcount. --
	soloAcc := mkAccount("Solo", "Label Solo")
	soloMsg, soloHash := insertMsg("solo-body-unique")
	addLabel(soloMsg, soloAcc.ProvenanceMailboxID)
	recordState(soloAcc.ID, soloMsg, 1)

	// The blob is referenced before purge (one message holds it). Blobs are
	// refcounted per messages row, so the principal's blob-hash set is a
	// faithful proxy: when the message is destroyed and the last reference
	// dropped, the hash leaves the set.
	if !containsStr(blobHashes(t, s, p.ID), soloHash) {
		t.Fatalf("solo blob hash should be referenced before purge")
	}

	res, err = store.RemoveIMAPImportAccount(ctx, s, p.ID, soloAcc.ID, true)
	if err != nil {
		t.Fatalf("RemoveIMAPImportAccount (purge solo): %v", err)
	}
	if res.MessagesDestroyed != 1 || res.LabelsDetached != 0 {
		t.Errorf("purge solo result = %+v; want {1,0}", res)
	}
	if _, err := s.Meta().GetMessage(ctx, soloMsg); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("purge solo: message should be destroyed, got %v", err)
	}
	// Blob reference dropped (refcount decremented to zero).
	if containsStr(blobHashes(t, s, p.ID), soloHash) {
		t.Errorf("purge solo: blob hash still referenced; refcount was not decremented")
	}

	// -- PURGE shared: two accounts claim one message; purge one keeps it. --
	accA := mkAccount("Shared A", "Label A")
	accB := mkAccount("Shared B", "Label B")
	sharedMsg, _ := insertMsg("shared-body-unique")
	addLabel(sharedMsg, accA.ProvenanceMailboxID)
	addLabel(sharedMsg, accB.ProvenanceMailboxID)
	recordState(accA.ID, sharedMsg, 1)
	recordState(accB.ID, sharedMsg, 1)
	beforeCount := memberCount(sharedMsg) // INBOX + Label A + Label B = 3

	res, err = store.RemoveIMAPImportAccount(ctx, s, p.ID, accA.ID, true)
	if err != nil {
		t.Fatalf("RemoveIMAPImportAccount (purge shared A): %v", err)
	}
	if res.MessagesDestroyed != 0 || res.LabelsDetached != 1 {
		t.Errorf("purge shared result = %+v; want {0,1}", res)
	}
	if _, err := s.Meta().GetMessage(ctx, sharedMsg); err != nil {
		t.Errorf("purge shared: message should survive (claimed by B), got %v", err)
	}
	if isMember(sharedMsg, accA.ProvenanceMailboxID) {
		t.Error("purge shared: account A's label should be removed")
	}
	if !isMember(sharedMsg, accB.ProvenanceMailboxID) {
		t.Error("purge shared: account B's label should be retained")
	}
	if got := memberCount(sharedMsg); got != beforeCount-1 {
		t.Errorf("purge shared: membership count = %d; want %d (only A's label removed)", got, beforeCount-1)
	}
}

// testIMAPImport_SetAccountState verifies SetIMAPImportAccountState
// updates state/last_error and only advances last_success_at when
// non-nil is passed.
func testIMAPImport_SetAccountState(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-state@example.com")

	acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID:      p.ID,
		AccountName:      "StateTest",
		Host:             "imap.example.com",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "user",
		AuthMethod:       store.IMAPImportAuthMethodPassword,
		CredentialCT:     []byte("v1:pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}

	// Transition to errored.
	if err := s.Meta().SetIMAPImportAccountState(ctx, acc.ID,
		store.IMAPImportAccountStateErrored, "auth failed", nil); err != nil {
		t.Fatalf("SetIMAPImportAccountState errored: %v", err)
	}
	got, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	if got.State != store.IMAPImportAccountStateErrored {
		t.Errorf("State = %q; want errored", got.State)
	}
	if got.LastError != "auth failed" {
		t.Errorf("LastError = %q; want auth failed", got.LastError)
	}
	if got.LastSuccessAt != nil {
		t.Error("LastSuccessAt should remain nil")
	}

	// Transition back to enabled with a success timestamp.
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.Meta().SetIMAPImportAccountState(ctx, acc.ID,
		store.IMAPImportAccountStateEnabled, "", &now); err != nil {
		t.Fatalf("SetIMAPImportAccountState enabled: %v", err)
	}
	got2, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount after re-enable: %v", err)
	}
	if got2.State != store.IMAPImportAccountStateEnabled {
		t.Errorf("State = %q; want enabled", got2.State)
	}
	if got2.LastError != "" {
		t.Errorf("LastError = %q; want empty", got2.LastError)
	}
	if got2.LastSuccessAt == nil || !got2.LastSuccessAt.Equal(now) {
		t.Errorf("LastSuccessAt = %v; want %v", got2.LastSuccessAt, now)
	}

	// SetIMAPImportAccountState on a non-existent id returns ErrNotFound.
	if err := s.Meta().SetIMAPImportAccountState(ctx, "nonexistent",
		store.IMAPImportAccountStateEnabled, "", nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetIMAPImportAccountState non-existent: want ErrNotFound, got %v", err)
	}
}

// testIMAPImport_FolderMapReplace verifies SetIMAPImportFolderMap
// replaces the whole mapping in one transaction.
func testIMAPImport_FolderMapReplace(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-fmap@example.com")
	acc := mustCreateIMAPImportAccount(t, s, p.ID, "FolderMap")

	// First write.
	e1 := []store.IMAPImportFolderMapEntry{
		{AccountID: acc.ID, UpstreamFolder: "INBOX", HeroldMailboxName: "INBOX"},
		{AccountID: acc.ID, UpstreamFolder: "Sent Mail", HeroldMailboxName: "Sent"},
	}
	if err := s.Meta().SetIMAPImportFolderMap(ctx, acc.ID, e1); err != nil {
		t.Fatalf("SetIMAPImportFolderMap (first): %v", err)
	}
	got, err := s.Meta().GetIMAPImportFolderMap(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportFolderMap: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d entries; want 2", len(got))
	}

	// Replace with a single entry.
	e2 := []store.IMAPImportFolderMapEntry{
		{AccountID: acc.ID, UpstreamFolder: "All Mail", HeroldMailboxName: "All Mail"},
	}
	if err := s.Meta().SetIMAPImportFolderMap(ctx, acc.ID, e2); err != nil {
		t.Fatalf("SetIMAPImportFolderMap (replace): %v", err)
	}
	got2, err := s.Meta().GetIMAPImportFolderMap(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportFolderMap after replace: %v", err)
	}
	if len(got2) != 1 {
		t.Fatalf("after replace: got %d entries; want 1", len(got2))
	}
	if got2[0].UpstreamFolder != "All Mail" {
		t.Errorf("UpstreamFolder = %q; want All Mail", got2[0].UpstreamFolder)
	}

	// Clear with empty slice.
	if err := s.Meta().SetIMAPImportFolderMap(ctx, acc.ID, nil); err != nil {
		t.Fatalf("SetIMAPImportFolderMap (clear): %v", err)
	}
	got3, err := s.Meta().GetIMAPImportFolderMap(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportFolderMap after clear: %v", err)
	}
	if len(got3) != 0 {
		t.Errorf("after clear: got %d entries; want 0", len(got3))
	}
}

// testIMAPImport_FolderCursorUpsertGet verifies UpsertIMAPImportFolderCursor
// inserts on first call and updates on subsequent calls.
func testIMAPImport_FolderCursorUpsertGet(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-cursor@example.com")
	acc := mustCreateIMAPImportAccount(t, s, p.ID, "Cursor")

	// Not found before first upsert.
	_, found, err := s.Meta().GetIMAPImportFolderCursor(ctx, acc.ID, "INBOX")
	if err != nil {
		t.Fatalf("GetIMAPImportFolderCursor (initial): %v", err)
	}
	if found {
		t.Error("cursor should not exist before first upsert")
	}

	cursor := store.IMAPImportFolderCursor{
		AccountID:      acc.ID,
		UpstreamFolder: "INBOX",
		UIDValidity:    12345,
		UIDNext:        100,
		LowWaterUID:    10,
		HighWaterUID:   99,
		HighestModSeq:  42,
	}
	if err := s.Meta().UpsertIMAPImportFolderCursor(ctx, cursor); err != nil {
		t.Fatalf("UpsertIMAPImportFolderCursor (insert): %v", err)
	}

	got, found, err := s.Meta().GetIMAPImportFolderCursor(ctx, acc.ID, "INBOX")
	if err != nil {
		t.Fatalf("GetIMAPImportFolderCursor (after insert): %v", err)
	}
	if !found {
		t.Fatal("cursor not found after upsert")
	}
	if got.UIDValidity != 12345 {
		t.Errorf("UIDValidity = %d; want 12345", got.UIDValidity)
	}
	if got.HighWaterUID != 99 {
		t.Errorf("HighWaterUID = %d; want 99", got.HighWaterUID)
	}
	if got.HighestModSeq != 42 {
		t.Errorf("HighestModSeq = %d; want 42", got.HighestModSeq)
	}

	// Update: advance high-water mark.
	cursor.HighWaterUID = 200
	cursor.HighestModSeq = 99
	if err := s.Meta().UpsertIMAPImportFolderCursor(ctx, cursor); err != nil {
		t.Fatalf("UpsertIMAPImportFolderCursor (update): %v", err)
	}
	got2, found, err := s.Meta().GetIMAPImportFolderCursor(ctx, acc.ID, "INBOX")
	if err != nil {
		t.Fatalf("GetIMAPImportFolderCursor (after update): %v", err)
	}
	if !found {
		t.Fatal("cursor not found after update")
	}
	if got2.HighWaterUID != 200 {
		t.Errorf("HighWaterUID after update = %d; want 200", got2.HighWaterUID)
	}
	if got2.HighestModSeq != 99 {
		t.Errorf("HighestModSeq after update = %d; want 99", got2.HighestModSeq)
	}
}

// testIMAPImport_FolderCursorDelete verifies DeleteIMAPImportFolderCursor
// (re #305): it removes only the targeted (account, upstreamFolder) cursor
// row, leaves a sibling folder's cursor and another account's cursor of the
// same folder name untouched, and returns ErrNotFound for an absent row.
func testIMAPImport_FolderCursorDelete(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-cursor-delete@example.com")
	acc := mustCreateIMAPImportAccount(t, s, p.ID, "CursorDelete")
	otherAcc := mustCreateIMAPImportAccount(t, s, p.ID, "CursorDeleteOther")

	for _, c := range []store.IMAPImportFolderCursor{
		{AccountID: acc.ID, UpstreamFolder: "INBOX", UIDValidity: 1, UIDNext: 10, HighWaterUID: 9},
		{AccountID: acc.ID, UpstreamFolder: "Archive", UIDValidity: 1, UIDNext: 20, HighWaterUID: 19},
		{AccountID: otherAcc.ID, UpstreamFolder: "INBOX", UIDValidity: 1, UIDNext: 30, HighWaterUID: 29},
	} {
		if err := s.Meta().UpsertIMAPImportFolderCursor(ctx, c); err != nil {
			t.Fatalf("UpsertIMAPImportFolderCursor(%+v): %v", c, err)
		}
	}

	if err := s.Meta().DeleteIMAPImportFolderCursor(ctx, acc.ID, "INBOX"); err != nil {
		t.Fatalf("DeleteIMAPImportFolderCursor: %v", err)
	}
	if _, found, err := s.Meta().GetIMAPImportFolderCursor(ctx, acc.ID, "INBOX"); err != nil {
		t.Fatalf("GetIMAPImportFolderCursor (post-delete): %v", err)
	} else if found {
		t.Error("deleted cursor row still found")
	}
	if _, found, err := s.Meta().GetIMAPImportFolderCursor(ctx, acc.ID, "Archive"); err != nil {
		t.Fatalf("GetIMAPImportFolderCursor (sibling folder): %v", err)
	} else if !found {
		t.Error("sibling folder's cursor was deleted; want it kept")
	}
	if _, found, err := s.Meta().GetIMAPImportFolderCursor(ctx, otherAcc.ID, "INBOX"); err != nil {
		t.Fatalf("GetIMAPImportFolderCursor (other account): %v", err)
	} else if !found {
		t.Error("other account's INBOX cursor was deleted; want it kept")
	}

	// Deleting an absent row returns ErrNotFound.
	if err := s.Meta().DeleteIMAPImportFolderCursor(ctx, acc.ID, "INBOX"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteIMAPImportFolderCursor (already gone) = %v; want ErrNotFound", err)
	}
}

// testIMAPImport_MessageStateUpsertAndLookups verifies UpsertIMAPImportMessageState
// and both lookup paths (by UID and by herold message id).
func testIMAPImport_MessageStateUpsertAndLookups(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-msgstate@example.com")
	acc := mustCreateIMAPImportAccount(t, s, p.ID, "MsgState")

	// Not found before first upsert.
	_, found, err := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 42)
	if err != nil {
		t.Fatalf("GetIMAPImportMessageState (initial): %v", err)
	}
	if found {
		t.Error("message state should not exist before upsert")
	}

	ms := store.IMAPImportMessageState{
		AccountID:       acc.ID,
		UpstreamFolder:  "INBOX",
		UpstreamUID:     42,
		HeroldMessageID: 1001,
		HeroldMailboxID: 2001,
		LastSyncedFlags: store.IMAPImportFlagSeen | store.IMAPImportFlagFlagged,

		UpstreamMessageID: "id-42@example.test",
		UpstreamSize:      4242,
	}
	if err := s.Meta().UpsertIMAPImportMessageState(ctx, ms); err != nil {
		t.Fatalf("UpsertIMAPImportMessageState: %v", err)
	}

	// Lookup by UID.
	got, found, err := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 42)
	if err != nil {
		t.Fatalf("GetIMAPImportMessageState: %v", err)
	}
	if !found {
		t.Fatal("message state not found after upsert")
	}
	if got.HeroldMessageID != 1001 {
		t.Errorf("HeroldMessageID = %d; want 1001", got.HeroldMessageID)
	}
	if got.HeroldMailboxID != 2001 {
		t.Errorf("HeroldMailboxID = %d; want 2001", got.HeroldMailboxID)
	}
	if got.LastSyncedFlags != (store.IMAPImportFlagSeen | store.IMAPImportFlagFlagged) {
		t.Errorf("LastSyncedFlags = %d; want Seen|Flagged", got.LastSyncedFlags)
	}
	if got.UpstreamMessageID != "id-42@example.test" || got.UpstreamSize != 4242 {
		t.Errorf("upstream identity = (%q, %d); want (id-42@example.test, 4242)", got.UpstreamMessageID, got.UpstreamSize)
	}

	// Lookup by herold message id.
	got2, found, err := s.Meta().GetIMAPImportMessageStateByMessage(ctx, acc.ID, 1001)
	if err != nil {
		t.Fatalf("GetIMAPImportMessageStateByMessage: %v", err)
	}
	if !found {
		t.Fatal("message state by message not found")
	}
	if got2.UpstreamUID != 42 {
		t.Errorf("UpstreamUID = %d; want 42", got2.UpstreamUID)
	}

	// Update: clear \Flagged.
	ms.LastSyncedFlags = store.IMAPImportFlagSeen
	if err := s.Meta().UpsertIMAPImportMessageState(ctx, ms); err != nil {
		t.Fatalf("UpsertIMAPImportMessageState (update): %v", err)
	}
	got3, _, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 42)
	if got3.LastSyncedFlags != store.IMAPImportFlagSeen {
		t.Errorf("LastSyncedFlags after update = %d; want Seen only", got3.LastSyncedFlags)
	}
	if got3.UpstreamMessageID != "id-42@example.test" || got3.UpstreamSize != 4242 {
		t.Errorf("upstream identity after update = (%q, %d); want it preserved", got3.UpstreamMessageID, got3.UpstreamSize)
	}

	// SetIMAPImportMessageStateIdentity: column-scoped, never inserts, only
	// fills an empty identity on a row that still names the herold message.
	legacy := store.IMAPImportMessageState{
		AccountID: acc.ID, UpstreamFolder: "INBOX", UpstreamUID: 43,
		HeroldMessageID: 1002, HeroldMailboxID: 2001, LastSyncedFlags: store.IMAPImportFlagFlagged,
	}
	if err := s.Meta().UpsertIMAPImportMessageState(ctx, legacy); err != nil {
		t.Fatalf("Upsert legacy: %v", err)
	}
	if ok, err := s.Meta().SetIMAPImportMessageStateIdentity(ctx, acc.ID, "INBOX", 44, 1002, "x@example.test", 10); err != nil || ok {
		t.Errorf("SetIdentity on a missing row = (%v, %v); want (false, nil)", ok, err)
	}
	if _, found, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 44); found {
		t.Error("SetIdentity inserted a row")
	}
	if ok, err := s.Meta().SetIMAPImportMessageStateIdentity(ctx, acc.ID, "INBOX", 43, 9999, "x@example.test", 10); err != nil || ok {
		t.Errorf("SetIdentity with a different herold message = (%v, %v); want (false, nil)", ok, err)
	}
	if ok, err := s.Meta().SetIMAPImportMessageStateIdentity(ctx, acc.ID, "INBOX", 43, 1002, "x@example.test", 10); err != nil || !ok {
		t.Errorf("SetIdentity = (%v, %v); want (true, nil)", ok, err)
	}
	if ok, _ := s.Meta().SetIMAPImportMessageStateIdentity(ctx, acc.ID, "INBOX", 43, 1002, "y@example.test", 11); ok {
		t.Error("SetIdentity overwrote an existing identity")
	}
	gl, _, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 43)
	if gl.UpstreamMessageID != "x@example.test" || gl.UpstreamSize != 10 || gl.LastSyncedFlags != store.IMAPImportFlagFlagged || gl.HeroldMailboxID != 2001 {
		t.Errorf("row after SetIdentity = %+v", gl)
	}

	// SetIMAPImportMessageStateFlags / MoveIMAPImportMessageStatePlacement
	// (re #563): column-scoped, never insert, guarded by the read
	// herold_message_id (and, for the move, the read herold_mailbox_id).
	if ok, err := s.Meta().SetIMAPImportMessageStateFlags(ctx, acc.ID, "INBOX", 44, 1002, store.IMAPImportFlagSeen); err != nil || ok {
		t.Errorf("SetFlags on a missing row = (%v, %v); want (false, nil)", ok, err)
	}
	if _, found, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 44); found {
		t.Error("SetFlags inserted a row")
	}
	if ok, err := s.Meta().SetIMAPImportMessageStateFlags(ctx, acc.ID, "INBOX", 43, 9999, store.IMAPImportFlagSeen); err != nil || ok {
		t.Errorf("SetFlags with a different herold message = (%v, %v); want (false, nil)", ok, err)
	}
	if ok, err := s.Meta().SetIMAPImportMessageStateFlags(ctx, acc.ID, "INBOX", 43, 1002, store.IMAPImportFlagSeen); err != nil || !ok {
		t.Errorf("SetFlags = (%v, %v); want (true, nil)", ok, err)
	}
	gf, _, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 43)
	if gf.LastSyncedFlags != store.IMAPImportFlagSeen || gf.UpstreamMessageID != "x@example.test" || gf.UpstreamSize != 10 || gf.HeroldMailboxID != 2001 {
		t.Errorf("row after SetFlags = %+v; want only LastSyncedFlags changed", gf)
	}
	if ok, err := s.Meta().MoveIMAPImportMessageStatePlacement(ctx, acc.ID, "INBOX", 43, 1002, 7777, 2002, 2001, store.IMAPImportFlagSeen); err != nil || ok {
		t.Errorf("MovePlacement from a mailbox the row is not in = (%v, %v); want (false, nil)", ok, err)
	}
	if ok, err := s.Meta().MoveIMAPImportMessageStatePlacement(ctx, acc.ID, "INBOX", 44, 1002, 2001, 2002, 2001, store.IMAPImportFlagSeen); err != nil || ok {
		t.Errorf("MovePlacement on a missing row = (%v, %v); want (false, nil)", ok, err)
	}
	if _, found, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 44); found {
		t.Error("MovePlacement inserted a row")
	}
	if ok, err := s.Meta().MoveIMAPImportMessageStatePlacement(ctx, acc.ID, "INBOX", 43, 1002, 2001, 2002, 2001, store.IMAPImportFlagFlagged); err != nil || !ok {
		t.Errorf("MovePlacement = (%v, %v); want (true, nil)", ok, err)
	}
	gm, _, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 43)
	if gm.HeroldMailboxID != 2002 || gm.MappedMailboxID != 2001 ||
		gm.LastSyncedFlags != store.IMAPImportFlagSeen|store.IMAPImportFlagFlagged ||
		gm.UpstreamMessageID != "x@example.test" || gm.UpstreamSize != 10 {
		t.Errorf("row after MovePlacement = %+v", gm)
	}

	// EnsureIMAPImportMessageState (re #563): inserts when absent, leaves a
	// row naming the same herold message untouched, replaces a row naming a
	// different one.
	ens := store.IMAPImportMessageState{
		AccountID: acc.ID, UpstreamFolder: "INBOX", UpstreamUID: 60,
		HeroldMessageID: 3001, HeroldMailboxID: 2001, MappedMailboxID: 2001,
		LastSyncedFlags: store.IMAPImportFlagSeen, UpstreamMessageID: "e@example.test", UpstreamSize: 5,
	}
	if err := s.Meta().EnsureIMAPImportMessageState(ctx, ens); err != nil {
		t.Fatalf("Ensure (insert): %v", err)
	}
	if g, found, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 60); !found || g != ens {
		t.Errorf("Ensure insert: found=%v row=%+v want %+v", found, g, ens)
	}
	again := ens
	again.HeroldMailboxID, again.MappedMailboxID, again.LastSyncedFlags = 2002, 0, 0
	again.UpstreamMessageID, again.UpstreamSize = "", 0
	if err := s.Meta().EnsureIMAPImportMessageState(ctx, again); err != nil {
		t.Fatalf("Ensure (same message): %v", err)
	}
	if g, _, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 60); g != ens {
		t.Errorf("Ensure rewrote a row naming the same message: %+v want %+v", g, ens)
	}
	other := again
	other.HeroldMessageID = 3002
	if err := s.Meta().EnsureIMAPImportMessageState(ctx, other); err != nil {
		t.Fatalf("Ensure (different message): %v", err)
	}
	if g, _, _ := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 60); g != other {
		t.Errorf("Ensure did not replace a row naming a different message: %+v want %+v", g, other)
	}

	// GetIMAPImportMessageStateByMessage with non-existent message id.
	_, found, err = s.Meta().GetIMAPImportMessageStateByMessage(ctx, acc.ID, 9999)
	if err != nil {
		t.Fatalf("GetIMAPImportMessageStateByMessage (not found): %v", err)
	}
	if found {
		t.Error("found message state for non-existent herold message id")
	}
}

// testIMAPImport_CountMessagesByAccount verifies
// Metadata.CountIMAPImportMessagesByAccount counts distinct herold
// messages, not message_state rows -- a message tracked under two
// upstream folders by the same account counts once (issue #227,
// REQ-SUBACCT-09: the JMAP Identity surface's pre-separation
// messagesTotal count).
func testIMAPImport_CountMessagesByAccount(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-countmsg@example.com")
	acc := mustCreateIMAPImportAccount(t, s, p.ID, "CountMsg")
	other := mustCreateIMAPImportAccount(t, s, p.ID, "CountMsgOther")

	n, err := s.Meta().CountIMAPImportMessagesByAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("CountIMAPImportMessagesByAccount (empty): %v", err)
	}
	if n != 0 {
		t.Fatalf("count = %d; want 0 before any message_state rows", n)
	}

	for _, ms := range []store.IMAPImportMessageState{
		{AccountID: acc.ID, UpstreamFolder: "INBOX", UpstreamUID: 1, HeroldMessageID: 1001, HeroldMailboxID: 2001},
		{AccountID: acc.ID, UpstreamFolder: "INBOX", UpstreamUID: 2, HeroldMessageID: 1002, HeroldMailboxID: 2001},
		// Same message tracked under a second folder: must not double-count.
		{AccountID: acc.ID, UpstreamFolder: "Archive", UpstreamUID: 1, HeroldMessageID: 1001, HeroldMailboxID: 2002},
		// A different account's rows must not be counted.
		{AccountID: other.ID, UpstreamFolder: "INBOX", UpstreamUID: 1, HeroldMessageID: 1003, HeroldMailboxID: 2001},
	} {
		if err := s.Meta().UpsertIMAPImportMessageState(ctx, ms); err != nil {
			t.Fatalf("UpsertIMAPImportMessageState: %v", err)
		}
	}

	n, err = s.Meta().CountIMAPImportMessagesByAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("CountIMAPImportMessagesByAccount: %v", err)
	}
	if n != 2 {
		t.Fatalf("count = %d; want 2 distinct messages", n)
	}
	n, err = s.Meta().CountIMAPImportMessagesByAccount(ctx, other.ID)
	if err != nil {
		t.Fatalf("CountIMAPImportMessagesByAccount(other): %v", err)
	}
	if n != 1 {
		t.Fatalf("other account count = %d; want 1", n)
	}
}

// testIMAPImport_CredentialCTValidation verifies that CreateIMAPImportAccount
// rejects a non-v1: credential (REQ-IMAP-IMP-70).
func testIMAPImport_CredentialCTValidation(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-ct@example.com")

	_, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID:      p.ID,
		AccountName:      "BadCT",
		Host:             "imap.example.com",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "user",
		AuthMethod:       store.IMAPImportAuthMethodPassword,
		CredentialCT:     []byte("plaintext-password"), // no v1: prefix
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
	})
	if err == nil {
		t.Fatal("CreateIMAPImportAccount with bare credential: expected rejection, got nil")
	}
	if !errors.Is(err, store.ErrInvalidArgument) {
		t.Errorf("want ErrInvalidArgument, got %v", err)
	}
}

// testIMAPImport_NullBackfillFloor verifies that a nil BackfillFloorDate
// round-trips as nil (meaning "all" / no floor, REQ-IMAP-IMP-15).
func testIMAPImport_NullBackfillFloor(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-nofloar@example.com")

	acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID:       p.ID,
		AccountName:       "NoFloor",
		Host:              "imap.example.com",
		Port:              993,
		TLSMode:           store.IMAPImportTLSModeImplicit,
		Username:          "user",
		AuthMethod:        store.IMAPImportAuthMethodPassword,
		BackfillFloorDate: nil,
		CredentialCT:      []byte("v1:pw"),
		State:             store.IMAPImportAccountStateEnabled,
		DeletePropagates:  true,
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}
	if acc.BackfillFloorDate != nil {
		t.Errorf("BackfillFloorDate = %v; want nil", acc.BackfillFloorDate)
	}
	got, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	if got.BackfillFloorDate != nil {
		t.Errorf("Get BackfillFloorDate = %v; want nil", got.BackfillFloorDate)
	}
}

// testIMAPImport_DeleteNotFound verifies DeleteIMAPImportAccount returns
// ErrNotFound when the account does not belong to the supplied principal.
func testIMAPImport_DeleteNotFound(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p1 := mustInsertPrincipal(t, s, "imap-delnf1@example.com")
	p2 := mustInsertPrincipal(t, s, "imap-delnf2@example.com")
	acc := mustCreateIMAPImportAccount(t, s, p1.ID, "WrongOwner")

	// Delete using wrong principal.
	err := s.Meta().DeleteIMAPImportAccount(ctx, p2.ID, acc.ID)
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteIMAPImportAccount wrong principal: want ErrNotFound, got %v", err)
	}
}

// testIMAPImport_DebugLog verifies that the debug_log flag round-trips through
// CreateIMAPImportAccount (default false) and UpdateIMAPImportAccount with
// a non-nil DebugLog pointer (re #138, REQ-IMAP-IMP-XX).
func testIMAPImport_DebugLog(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-debuglog@example.com")

	// Created accounts default to debug_log = false.
	acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID:      p.ID,
		AccountName:      "DebugLogTest",
		Host:             "imap.example.com",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "user",
		AuthMethod:       store.IMAPImportAuthMethodPassword,
		CredentialCT:     []byte("v1:pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: false,
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}
	if acc.DebugLog {
		t.Error("DebugLog = true on fresh account; want false")
	}

	// Flip debug_log on via Update (pointer = non-nil).
	trueBool := true
	updated, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID:               acc.ID,
		PrincipalID:      p.ID,
		AccountName:      acc.AccountName,
		Host:             acc.Host,
		Port:             acc.Port,
		TLSMode:          acc.TLSMode,
		Username:         acc.Username,
		AuthMethod:       acc.AuthMethod,
		State:            acc.State,
		DeletePropagates: acc.DeletePropagates,
		DebugLog:         &trueBool,
	})
	if err != nil {
		t.Fatalf("UpdateIMAPImportAccount (enable debug): %v", err)
	}
	if !updated.DebugLog {
		t.Error("DebugLog = false after enabling; want true")
	}

	// Round-trip via Get.
	got, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount after debug enable: %v", err)
	}
	if !got.DebugLog {
		t.Error("DebugLog = false in Get after enabling; want true")
	}

	// Flip back off via Update with nil leaves it unchanged; explicit false turns it off.
	falseBool := false
	updated2, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID:               acc.ID,
		PrincipalID:      p.ID,
		AccountName:      acc.AccountName,
		Host:             acc.Host,
		Port:             acc.Port,
		TLSMode:          acc.TLSMode,
		Username:         acc.Username,
		AuthMethod:       acc.AuthMethod,
		State:            acc.State,
		DeletePropagates: acc.DeletePropagates,
		DebugLog:         &falseBool,
	})
	if err != nil {
		t.Fatalf("UpdateIMAPImportAccount (disable debug): %v", err)
	}
	if updated2.DebugLog {
		t.Error("DebugLog = true after disabling; want false")
	}

	// nil pointer preserves the current value (now false).
	updated3, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID:               acc.ID,
		PrincipalID:      p.ID,
		AccountName:      acc.AccountName,
		Host:             acc.Host,
		Port:             acc.Port,
		TLSMode:          acc.TLSMode,
		Username:         acc.Username,
		AuthMethod:       acc.AuthMethod,
		State:            acc.State,
		DeletePropagates: acc.DeletePropagates,
		DebugLog:         nil, // preserve
	})
	if err != nil {
		t.Fatalf("UpdateIMAPImportAccount (nil = preserve): %v", err)
	}
	if updated3.DebugLog {
		t.Error("DebugLog changed to true after nil-preserve update; want false")
	}
}

// testIMAPImport_ExcludedFolders verifies that ExcludedFolders round-trips
// through Create/Get, that Update replaces it, and that an explicit empty
// slice clears it (re #303/#305).
func testIMAPImport_ExcludedFolders(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-exclfold@example.com")

	acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID:      p.ID,
		AccountName:      "Excl",
		Host:             "imap.example.com",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "user",
		AuthMethod:       store.IMAPImportAuthMethodPassword,
		CredentialCT:     []byte("v1:pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
		ExcludedFolders:  []string{"Promo", "Social"},
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}
	if len(acc.ExcludedFolders) != 2 || acc.ExcludedFolders[0] != "Promo" || acc.ExcludedFolders[1] != "Social" {
		t.Errorf("create-returned ExcludedFolders = %v; want [Promo Social]", acc.ExcludedFolders)
	}

	got, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	if len(got.ExcludedFolders) != 2 || got.ExcludedFolders[0] != "Promo" || got.ExcludedFolders[1] != "Social" {
		t.Errorf("Get ExcludedFolders = %v; want [Promo Social]", got.ExcludedFolders)
	}

	// An account created without ExcludedFolders round-trips to nil/empty,
	// not a one-element slice of the empty string.
	acc2 := mustCreateIMAPImportAccount(t, s, p.ID, "NoExclusions")
	if len(acc2.ExcludedFolders) != 0 {
		t.Errorf("ExcludedFolders on a plain create = %v; want empty", acc2.ExcludedFolders)
	}

	// Update replaces the list.
	upd, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID:               acc.ID,
		PrincipalID:      p.ID,
		AccountName:      got.AccountName,
		Host:             got.Host,
		Port:             got.Port,
		TLSMode:          got.TLSMode,
		Username:         got.Username,
		AuthMethod:       got.AuthMethod,
		State:            got.State,
		DeletePropagates: got.DeletePropagates,
		ExcludedFolders:  []string{"Newsletters"},
	})
	if err != nil {
		t.Fatalf("UpdateIMAPImportAccount: %v", err)
	}
	if len(upd.ExcludedFolders) != 1 || upd.ExcludedFolders[0] != "Newsletters" {
		t.Errorf("updated ExcludedFolders = %v; want [Newsletters]", upd.ExcludedFolders)
	}

	// Update with an explicit empty slice clears it.
	upd2, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID:               acc.ID,
		PrincipalID:      p.ID,
		AccountName:      got.AccountName,
		Host:             got.Host,
		Port:             got.Port,
		TLSMode:          got.TLSMode,
		Username:         got.Username,
		AuthMethod:       got.AuthMethod,
		State:            got.State,
		DeletePropagates: got.DeletePropagates,
		ExcludedFolders:  []string{},
	})
	if err != nil {
		t.Fatalf("UpdateIMAPImportAccount (clear): %v", err)
	}
	if len(upd2.ExcludedFolders) != 0 {
		t.Errorf("cleared ExcludedFolders = %v; want empty", upd2.ExcludedFolders)
	}
}

// testIMAPImport_OwnAddresses verifies that OwnAddresses (re #396, third
// round) round-trips through Create/Get exactly like ExcludedFolders,
// that Update replaces it, that an explicit empty slice clears it, and
// that OwnAddressesComplete() reflects it.
func testIMAPImport_OwnAddresses(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-ownaddr@example.com")

	acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID:      p.ID,
		AccountName:      "Own",
		Host:             "imap.example.com",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "user",
		AuthMethod:       store.IMAPImportAuthMethodPassword,
		CredentialCT:     []byte("v1:pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
		OwnAddresses:     []string{"info@example.com", "vorstand@example.com"},
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}
	if len(acc.OwnAddresses) != 2 || acc.OwnAddresses[0] != "info@example.com" || acc.OwnAddresses[1] != "vorstand@example.com" {
		t.Errorf("create-returned OwnAddresses = %v; want [info@example.com vorstand@example.com]", acc.OwnAddresses)
	}
	if !acc.OwnAddressesComplete() {
		t.Error("OwnAddressesComplete() = false; want true for a configured own-address list")
	}

	got, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	if len(got.OwnAddresses) != 2 {
		t.Errorf("Get OwnAddresses = %v; want 2 entries", got.OwnAddresses)
	}

	// An account created without OwnAddresses round-trips to nil/empty
	// and is not "complete" absent a learning pass.
	acc2 := mustCreateIMAPImportAccount(t, s, p.ID, "NoOwnAddresses")
	if len(acc2.OwnAddresses) != 0 {
		t.Errorf("OwnAddresses on a plain create = %v; want empty", acc2.OwnAddresses)
	}
	if acc2.OwnAddressesComplete() {
		t.Error("OwnAddressesComplete() = true; want false with no configured list and no learning pass")
	}

	// Update replaces the list.
	upd, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID:               acc.ID,
		PrincipalID:      p.ID,
		AccountName:      got.AccountName,
		Host:             got.Host,
		Port:             got.Port,
		TLSMode:          got.TLSMode,
		Username:         got.Username,
		AuthMethod:       got.AuthMethod,
		State:            got.State,
		DeletePropagates: got.DeletePropagates,
		OwnAddresses:     []string{"single@example.com"},
	})
	if err != nil {
		t.Fatalf("UpdateIMAPImportAccount: %v", err)
	}
	if len(upd.OwnAddresses) != 1 || upd.OwnAddresses[0] != "single@example.com" {
		t.Errorf("updated OwnAddresses = %v; want [single@example.com]", upd.OwnAddresses)
	}

	// Update with an explicit empty slice clears it.
	upd2, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID:               acc.ID,
		PrincipalID:      p.ID,
		AccountName:      got.AccountName,
		Host:             got.Host,
		Port:             got.Port,
		TLSMode:          got.TLSMode,
		Username:         got.Username,
		AuthMethod:       got.AuthMethod,
		State:            got.State,
		DeletePropagates: got.DeletePropagates,
		OwnAddresses:     []string{},
	})
	if err != nil {
		t.Fatalf("UpdateIMAPImportAccount (clear): %v", err)
	}
	if len(upd2.OwnAddresses) != 0 {
		t.Errorf("cleared OwnAddresses = %v; want empty", upd2.OwnAddresses)
	}
}

// testIMAPImport_LearnedAddresses verifies SetIMAPImportLearnedAddresses
// (re #396, third round): AddressesLearnedAt is nil before the first
// call regardless of OwnAddresses, becomes non-nil after any call
// (marking OwnAddressesComplete() true) even when the learned set is
// empty, and LearnedAddresses is sorted and deduplicated.
func testIMAPImport_LearnedAddresses(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-learnedaddr@example.com")
	acc := mustCreateIMAPImportAccount(t, s, p.ID, "Learned")

	if acc.AddressesLearnedAt != nil {
		t.Fatalf("AddressesLearnedAt on a plain create = %v; want nil", acc.AddressesLearnedAt)
	}
	if acc.OwnAddressesComplete() {
		t.Error("OwnAddressesComplete() = true before any learning pass; want false")
	}

	// A pass that finds nothing still marks the set complete.
	if err := s.Meta().SetIMAPImportLearnedAddresses(ctx, acc.ID, nil); err != nil {
		t.Fatalf("SetIMAPImportLearnedAddresses (empty): %v", err)
	}
	got, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	if got.AddressesLearnedAt == nil {
		t.Fatal("AddressesLearnedAt = nil after SetIMAPImportLearnedAddresses; want non-nil")
	}
	if len(got.LearnedAddresses) != 0 {
		t.Errorf("LearnedAddresses after an empty pass = %v; want empty (not nil-vs-empty ambiguous)", got.LearnedAddresses)
	}
	if !got.OwnAddressesComplete() {
		t.Error("OwnAddressesComplete() = false after a completed (empty) learning pass; want true")
	}

	// A later pass replaces the list, deduplicated and sorted.
	if err := s.Meta().SetIMAPImportLearnedAddresses(ctx, acc.ID,
		[]string{"vorstand@example.com", "info@example.com", "info@example.com"}); err != nil {
		t.Fatalf("SetIMAPImportLearnedAddresses: %v", err)
	}
	got2, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	want := []string{"info@example.com", "vorstand@example.com"}
	if len(got2.LearnedAddresses) != len(want) || got2.LearnedAddresses[0] != want[0] || got2.LearnedAddresses[1] != want[1] {
		t.Errorf("LearnedAddresses = %v; want %v", got2.LearnedAddresses, want)
	}

	if err := s.Meta().SetIMAPImportLearnedAddresses(ctx, "does-not-exist", nil); err == nil {
		t.Error("SetIMAPImportLearnedAddresses on an unknown account id: want an error")
	}
}

// testIMAPImport_MessageStateByFolderAndDelete verifies
// ListIMAPImportMessageStatesByFolder scopes to one (account, folder) pair
// and DeleteIMAPImportMessageState removes exactly the targeted row,
// leaving state rows for other folders/accounts untouched (re #303).
func testIMAPImport_MessageStateByFolderAndDelete(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-msgstate-folder@example.com")
	acc := mustCreateIMAPImportAccount(t, s, p.ID, "ByFolder")
	otherAcc := mustCreateIMAPImportAccount(t, s, p.ID, "OtherAccount")

	rows := []store.IMAPImportMessageState{
		{AccountID: acc.ID, UpstreamFolder: "INBOX", UpstreamUID: 1, HeroldMessageID: 101, HeroldMailboxID: 201},
		{AccountID: acc.ID, UpstreamFolder: "INBOX", UpstreamUID: 2, HeroldMessageID: 102, HeroldMailboxID: 201},
		{AccountID: acc.ID, UpstreamFolder: "Archive", UpstreamUID: 1, HeroldMessageID: 103, HeroldMailboxID: 202},
		{AccountID: otherAcc.ID, UpstreamFolder: "INBOX", UpstreamUID: 1, HeroldMessageID: 104, HeroldMailboxID: 203},
	}
	for _, r := range rows {
		if err := s.Meta().UpsertIMAPImportMessageState(ctx, r); err != nil {
			t.Fatalf("UpsertIMAPImportMessageState(%+v): %v", r, err)
		}
	}

	inbox, err := s.Meta().ListIMAPImportMessageStatesByFolder(ctx, acc.ID, "INBOX")
	if err != nil {
		t.Fatalf("ListIMAPImportMessageStatesByFolder(INBOX): %v", err)
	}
	if len(inbox) != 2 {
		t.Fatalf("INBOX rows = %d; want 2", len(inbox))
	}
	archive, err := s.Meta().ListIMAPImportMessageStatesByFolder(ctx, acc.ID, "Archive")
	if err != nil {
		t.Fatalf("ListIMAPImportMessageStatesByFolder(Archive): %v", err)
	}
	if len(archive) != 1 {
		t.Fatalf("Archive rows = %d; want 1", len(archive))
	}
	empty, err := s.Meta().ListIMAPImportMessageStatesByFolder(ctx, acc.ID, "NoSuchFolder")
	if err != nil {
		t.Fatalf("ListIMAPImportMessageStatesByFolder(NoSuchFolder): %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("NoSuchFolder rows = %d; want 0", len(empty))
	}

	// Delete one INBOX row; the other INBOX row, the Archive row, and the
	// other account's INBOX row must survive untouched.
	if err := s.Meta().DeleteIMAPImportMessageState(ctx, acc.ID, "INBOX", 1); err != nil {
		t.Fatalf("DeleteIMAPImportMessageState: %v", err)
	}
	if _, found, err := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 1); err != nil {
		t.Fatalf("GetIMAPImportMessageState (post-delete): %v", err)
	} else if found {
		t.Error("deleted row still found")
	}
	if _, found, err := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "INBOX", 2); err != nil {
		t.Fatalf("GetIMAPImportMessageState (sibling uid): %v", err)
	} else if !found {
		t.Error("sibling INBOX row (uid=2) was deleted; want it kept")
	}
	if _, found, err := s.Meta().GetIMAPImportMessageState(ctx, acc.ID, "Archive", 1); err != nil {
		t.Fatalf("GetIMAPImportMessageState (Archive): %v", err)
	} else if !found {
		t.Error("Archive row was deleted; want it kept")
	}
	if _, found, err := s.Meta().GetIMAPImportMessageState(ctx, otherAcc.ID, "INBOX", 1); err != nil {
		t.Fatalf("GetIMAPImportMessageState (other account): %v", err)
	} else if !found {
		t.Error("other account's INBOX row was deleted; want it kept")
	}

	// Deleting an absent row returns ErrNotFound.
	if err := s.Meta().DeleteIMAPImportMessageState(ctx, acc.ID, "INBOX", 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteIMAPImportMessageState (already gone) = %v; want ErrNotFound", err)
	}
}

// mustCreateIMAPImportAccount is a test helper that creates an account
// and fails the test on error.
func mustCreateIMAPImportAccount(t *testing.T, s store.Store, pid store.PrincipalID, name string) store.IMAPImportAccount {
	t.Helper()
	acc, err := s.Meta().CreateIMAPImportAccount(ctxT(t), store.IMAPImportAccountCreate{
		PrincipalID:      pid,
		AccountName:      name,
		Host:             "imap.example.com",
		Port:             993,
		TLSMode:          store.IMAPImportTLSModeImplicit,
		Username:         "user",
		AuthMethod:       store.IMAPImportAuthMethodPassword,
		CredentialCT:     []byte("v1:test-pw"),
		State:            store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
	})
	if err != nil {
		t.Fatalf("mustCreateIMAPImportAccount %q: %v", name, err)
	}
	return acc
}

// testIMAPImport_OAuthCredential verifies the consent write: it changes the
// credential columns of an existing row of the owner, revives an errored
// account, never inserts, and a later host or auth method change detaches the
// provider (re #602).
func testIMAPImport_OAuthCredential(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	p := mustInsertPrincipal(t, s, "imap-oauth@example.com")
	other := mustInsertPrincipal(t, s, "imap-oauth-other@example.com")
	acc, err := s.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID: p.ID, AccountName: "OAuth", Host: "imap.example.com", Port: 993,
		TLSMode: store.IMAPImportTLSModeImplicit, Username: "u",
		AuthMethod: store.IMAPImportAuthMethodPassword, CredentialCT: []byte("v1:pw"),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	get := func() store.IMAPImportAccount {
		t.Helper()
		got, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		return got
	}
	if got := get(); got.OAuthProvider != "" {
		t.Fatalf("new row provider = %q", got.OAuthProvider)
	}
	if err := s.Meta().SetIMAPImportAccountState(ctx, acc.ID, store.IMAPImportAccountStateErrored, "boom", nil); err != nil {
		t.Fatalf("errored: %v", err)
	}
	if _, err := s.Meta().SetExternalAccountRefused(ctx, store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: acc.ID}, true); err != nil {
		t.Fatalf("refused: %v", err)
	}
	if err := s.Meta().SetIMAPImportOAuthCredential(ctx, other.ID, acc.ID, "google", []byte("v1:x")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign owner: %v", err)
	}
	if err := s.Meta().SetIMAPImportOAuthCredential(ctx, p.ID, acc.ID, "google", []byte("plain")); err == nil {
		t.Fatal("unsealed credential accepted")
	}
	if err := s.Meta().SetIMAPImportOAuthCredential(ctx, p.ID, acc.ID, "google", []byte("v1:rt")); err != nil {
		t.Fatalf("set: %v", err)
	}
	got := get()
	if got.OAuthProvider != "google" || got.AuthMethod != store.IMAPImportAuthMethodXOAuth2 ||
		string(got.CredentialCT) != "v1:rt" || got.State != store.IMAPImportAccountStateEnabled ||
		got.LastError != "" || !got.RefusedSince.IsZero() || got.Host != "imap.example.com" {
		t.Fatalf("after consent: %+v", got)
	}
	update := func(host string, method store.IMAPImportAuthMethod) store.IMAPImportAccount {
		t.Helper()
		if _, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
			ID: acc.ID, PrincipalID: p.ID, AccountName: "Renamed", Host: host, Port: 993,
			TLSMode: store.IMAPImportTLSModeImplicit, Username: "u", AuthMethod: method,
			State: store.IMAPImportAccountStateDisabled,
		}); err != nil {
			t.Fatalf("update: %v", err)
		}
		return get()
	}
	if got := update("imap.example.com", store.IMAPImportAuthMethodXOAuth2); got.OAuthProvider != "google" {
		t.Fatalf("unrelated edit provider = %q", got.OAuthProvider)
	}
	if got := update("imap.other.example", store.IMAPImportAuthMethodXOAuth2); got.OAuthProvider != "" {
		t.Fatalf("new host provider = %q", got.OAuthProvider)
	}
	if err := s.Meta().SetIMAPImportOAuthCredential(ctx, p.ID, acc.ID, "google", []byte("v1:rt2")); err != nil {
		t.Fatalf("set again: %v", err)
	}
	// The disabled account stays disabled.
	if got := get(); got.State != store.IMAPImportAccountStateDisabled {
		t.Fatalf("state = %q", got.State)
	}
	if got := update("imap.other.example", store.IMAPImportAuthMethodPassword); got.OAuthProvider != "" {
		t.Fatalf("password provider = %q", got.OAuthProvider)
	}
	// An account that errored during the cutover resumes the cutover.
	setState := func(state store.IMAPImportAccountState) {
		t.Helper()
		if err := s.Meta().SetIMAPImportAccountState(ctx, acc.ID, state, "boom", nil); err != nil {
			t.Fatalf("state %s: %v", state, err)
		}
	}
	consent := func() store.IMAPImportAccountState {
		t.Helper()
		if err := s.Meta().SetIMAPImportOAuthCredential(ctx, p.ID, acc.ID, "google", []byte("v1:rt3")); err != nil {
			t.Fatalf("consent: %v", err)
		}
		return get().State
	}
	setState(store.IMAPImportAccountStateMigrating)
	setState(store.IMAPImportAccountStateErrored)
	setState(store.IMAPImportAccountStateErrored)
	// An edit that keeps the account errored keeps the interrupted cutover.
	if _, err := s.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID: acc.ID, PrincipalID: p.ID, AccountName: "Edited", Host: "imap.other.example", Port: 993,
		TLSMode: store.IMAPImportTLSModeImplicit, Username: "u", AuthMethod: store.IMAPImportAuthMethodXOAuth2,
		State: store.IMAPImportAccountStateErrored,
	}); err != nil {
		t.Fatalf("edit: %v", err)
	}
	if got := consent(); got != store.IMAPImportAccountStateMigrating {
		t.Fatalf("errored cutover after consent = %q", got)
	}
	// An account re-enabled and errored while mirroring resumes mirroring.
	setState(store.IMAPImportAccountStateErrored)
	setState(store.IMAPImportAccountStateEnabled)
	setState(store.IMAPImportAccountStateErrored)
	if got := consent(); got != store.IMAPImportAccountStateEnabled {
		t.Fatalf("errored mirror after consent = %q", got)
	}
	if err := s.Meta().DeleteIMAPImportAccount(ctx, p.ID, acc.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := s.Meta().SetIMAPImportOAuthCredential(ctx, p.ID, acc.ID, "google", []byte("v1:rt")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("removed row: %v", err)
	}
	if _, err := s.Meta().GetIMAPImportAccount(ctx, acc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("removed row reappeared: %v", err)
	}
}
