package stream

import (
	"testing"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	bolt "go.etcd.io/bbolt"
)

// newAlerts opens the alert repository on db, as serve does at startup.
func newAlerts(t testing.TB, db *bolt.DB) *alert.Repository {
	t.Helper()
	alerts, err := alert.NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	return alerts
}
