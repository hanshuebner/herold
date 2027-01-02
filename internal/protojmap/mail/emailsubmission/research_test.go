package emailsubmission

import (
	"context"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
	substate "github.com/hanshuebner/herold/internal/submissionstate"
)

// TestExternalSubmission_RecordsHost checks that the server used for an
// external submission is stored with it (REQ-ADM-306).
func TestExternalSubmission_RecordsHost_SQLite(t *testing.T) {
	testRecordsHost(t, openSQLiteStore(t))
}

func TestExternalSubmission_RecordsHost_Postgres(t *testing.T) {
	testRecordsHost(t, openPostgresStore(t))
}

func testRecordsHost(t *testing.T, st store.Store) {
	f := park(t, st, nil)
	describe := func() substate.Detail {
		rows, err := st.Meta().ListAdminSubmissions(context.Background(), store.AdminSubmissionFilter{})
		if err != nil || len(rows) != 1 {
			t.Fatalf("ListAdminSubmissions: %v %v", rows, err)
		}
		return substate.Describe(rows[0], nil)
	}
	if got := describe().Host; got != "smtp.remote.test" {
		t.Fatalf("host after the first attempt = %q", got)
	}
	f.tick(5 * time.Minute)
	if got := describe().Host; got != "smtp.remote.test" {
		t.Fatalf("host after a retry = %q", got)
	}
}
