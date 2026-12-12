// Package cmd holds the engine's run modes as cobra commands.
package cmd

import (
	"log/slog"
	"os"

	"github.com/spf13/cobra"
)

var root = &cobra.Command{
	Use:          "alertengine",
	Short:        "Market alert engine: traders describe events, the engine notifies them once",
	SilenceUsage: true,
}

// Execute runs the command line.
func Execute() error {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	return root.Execute()
}
