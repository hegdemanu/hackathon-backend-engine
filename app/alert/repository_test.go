package alert

import (
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/store"
	bolt "go.etcd.io/bbolt"
)

func TestSinceSeeksByDetectionTime(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"), Bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo, err := NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	err = db.Update(func(tx *bolt.Tx) error {
		for _, a := range []*Alert{
			{UserID: "u1", RuleID: "r1", DetectedAt: base},
			{UserID: "u1", RuleID: "r2", DetectedAt: base.Add(time.Second)},
			{UserID: "u1", RuleID: "r3", DetectedAt: base.Add(time.Second)},   // same instant: both kept
			{UserID: "u10", RuleID: "other", DetectedAt: base.Add(time.Hour)}, // a user whose id extends u1
		} {
			if err := repo.Insert(tx, a); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		since time.Time
		limit int
		want  []string
	}{
		{"zero time returns all", time.Time{}, 10, []string{"r1", "r2", "r3"}},
		{"since is inclusive", base.Add(time.Second), 10, []string{"r2", "r3"}},
		{"after the last", base.Add(time.Minute), 10, nil},
		{"limit", time.Time{}, 2, []string{"r1", "r2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The live index and one rebuilt from the log at startup agree.
			for _, r := range []*Repository{repo, restarted} {
				got, err := r.Since("u1", tt.since, tt.limit)
				if err != nil {
					t.Fatal(err)
				}
				if len(got) != len(tt.want) {
					t.Fatalf("got %d alerts, want %v", len(got), tt.want)
				}
				for i, a := range got {
					if a.RuleID != tt.want[i] {
						t.Fatalf("alert %d = %s, want %s", i, a.RuleID, tt.want[i])
					}
				}
			}
		})
	}
}

func TestOutOfOrderDetectionIsServedInOrder(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"), Bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo, err := NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	// Shard workers detect in parallel, so the committer can save a later
	// detection first.
	err = db.Update(func(tx *bolt.Tx) error {
		for _, a := range []*Alert{
			{UserID: "u1", RuleID: "late", DetectedAt: base.Add(time.Second)},
			{UserID: "u1", RuleID: "early", DetectedAt: base},
		} {
			if err := repo.Insert(tx, a); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.Since("u1", time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].RuleID != "early" || got[1].RuleID != "late" {
		t.Fatalf("got %+v, want early then late", got)
	}
}

func TestLegacyAlertsMoveIntoTheLog(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"), legacyBucket, Bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	at := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	const legacySeq = 7
	err = db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(legacyBucket))
		if err := b.SetSequence(legacySeq); err != nil {
			return err
		}
		data, err := json.Marshal(legacyRecord{Alert: Alert{ID: "a_7", RuleID: "r1", DetectedAt: at}, UserID: "u1"})
		if err != nil {
			return err
		}
		key := binary.BigEndian.AppendUint64(append([]byte("u1"), 0), uint64(at.UnixNano()))
		return b.Put(binary.BigEndian.AppendUint64(key, legacySeq), data)
	})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := NewRepository(db)
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.Since("u1", time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "a_7" || got[0].RuleID != "r1" {
		t.Fatalf("migrated alerts = %+v", got)
	}
	var next *Alert
	err = db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte(legacyBucket)) != nil {
			t.Error("legacy bucket kept")
		}
		next = &Alert{UserID: "u1", RuleID: "r2", DetectedAt: at}
		return repo.Insert(tx, next)
	})
	if err != nil {
		t.Fatal(err)
	}
	if next.ID != "a_8" {
		t.Fatalf("new alert id = %s, want a_8 after the migrated a_7", next.ID)
	}
}
