package db

import (
	"fmt"
	"os"
	"testing"
)

// TestLiveDatabase opens the real pear database and reads sessions.
// Skipped if the database doesn't exist.
func TestLiveDatabase(t *testing.T) {
	dbPath := DefaultDBPath()
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		t.Skip("database not found at", dbPath)
	}

	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	// Read latest session
	sess, err := store.LatestSession()
	if err != nil {
		t.Fatalf("LatestSession: %v", err)
	}
	if sess == nil {
		fmt.Println("No sessions in database")
		return
	}

	fmt.Printf("Latest session: id=%s locale=%s status=%s started=%s\n",
		sess.ID, sess.Locale, sess.Status, sess.StartedAt.Format("2006-01-02 15:04:05"))

	// Check for active session
	active, err := store.ActiveSession()
	if err != nil {
		t.Fatalf("ActiveSession: %v", err)
	}
	if active != nil {
		fmt.Printf("Active session: id=%s\n", active.ID)
	} else {
		fmt.Println("No active session")
	}
}
