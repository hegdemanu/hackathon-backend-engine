// Package cmd holds the engine's run modes as cobra commands.
package cmd

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/hegdemanu/hackathon-backend/internal/obs"
	"github.com/spf13/cobra"
)

var root = &cobra.Command{
	Use:           "alertengine",
	Short:         "Market alert engine: traders describe events, the engine notifies them once",
	SilenceUsage:  true,
	SilenceErrors: true, // main prints every error once, including ones from before cobra runs
}

// Execute runs the command line.
func Execute() error {
	level, err := obs.ParseLevel(os.Getenv(envLogLevel))
	if err != nil {
		return fmt.Errorf("%s: %w", envLogLevel, err)
	}
	slog.SetDefault(obs.NewLogger(os.Stdout, level))
	return root.Execute()
}
