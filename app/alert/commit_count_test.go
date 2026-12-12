package alert

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/hegdemanu/hackathon-backend/internal/obs"
	"github.com/hegdemanu/hackathon-backend/internal/store"
	"github.com/prometheus/client_golang/prometheus/testutil"
	bolt "go.etcd.io/bbolt"
)

func TestInsertCountsOnlyCommittedAlerts(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"), Bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	repo, err := NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	before := testutil.ToFloat64(obs.AlertsFired)

	errRollback := errors.New("rollback")
	err = db.Update(func(tx *bolt.Tx) error {
		if err := repo.Insert(tx, &Alert{UserID: "u", RuleID: "r"}); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(obs.AlertsFired) - before; got != 0 {
		t.Fatalf("rolled-back alert counted: %v", got)
	}
	if n := repo.Count(); n != 0 {
		t.Fatalf("rolled-back alert indexed: %d alerts", n)
	}

	err = db.Update(func(tx *bolt.Tx) error { return repo.Insert(tx, &Alert{UserID: "u", RuleID: "r"}) })
	if err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(obs.AlertsFired) - before; got != 1 {
		t.Fatalf("committed alerts counted = %v, want 1", got)
	}
}
