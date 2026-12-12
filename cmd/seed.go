package cmd

import (
	"fmt"
	"os"

	"github.com/hegdemanu/hackathon-backend/app/alert"
	"github.com/hegdemanu/hackathon-backend/app/rule"
	"github.com/hegdemanu/hackathon-backend/app/stream"
	"github.com/hegdemanu/hackathon-backend/internal/loadtest"
	"github.com/hegdemanu/hackathon-backend/internal/store"
	"github.com/spf13/cobra"
)

func init() {
	var path string
	var rules, symbols int
	c := &cobra.Command{
		Use:   "seed",
		Short: "Write synthetic stream rules into a fresh database, for restart tests at scale",
		RunE: func(*cobra.Command, []string) error {
			if _, err := os.Stat(path); err == nil {
				return fmt.Errorf("%s exists: seed writes a fresh database only", path)
			}
			db, err := store.Open(path, rule.Bucket, alert.Bucket, stream.StateBucket, stream.SymbolBucket)
			if err != nil {
				return err
			}
			defer func() { _ = db.Close() }()
			if err := loadtest.Seed(db, rules, symbols); err != nil {
				return err
			}
			fmt.Printf("seeded %d rules over %d symbols into %s\n", rules, symbols, path)
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&path, "db", "", "database file to create")
	f.IntVar(&rules, "rules", 1_000_000, "rules to write, one per user")
	f.IntVar(&symbols, "symbols", 5_000, "distinct symbols")
	_ = c.MarkFlagRequired("db")
	root.AddCommand(c)
}
