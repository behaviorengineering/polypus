package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/rollup"
	"github.com/spf13/cobra"
)

func newRollupCmd() *cobra.Command {
	var days int
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "rollup",
		Short:   "Daily observability rollups in SQLite",
		GroupID: groupInspect,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	show := &cobra.Command{
		Use:   "show",
		Short: "Print stored daily rollup rows",
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := config.ResolveRollupDBPath()
			if err != nil {
				return err
			}
			if _, err := os.Stat(path); err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return derrors.New(derrors.CodeNotFound, "polypus rollup show", "rollup database missing").
						With("path", path)
				}
				return derrors.Wrap(err, derrors.CodeNotReady, "polypus rollup show", "stat")
			}
			store, err := rollup.Config{Path: path, Clock: func() time.Time { return time.Now().UTC() }}.CreateStore()
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()
			ctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Second)
			defer cancel()
			rows, err := store.ListDays(ctx, days)
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(rows)
			}
			for _, row := range rows {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s cheap=%d strong=%d tokens=%d fail_open=%d\n",
					row.Day, row.CheapCount, row.StrongCount, row.TokenTotal, row.FailOpenTotal)
				if err != nil {
					return err
				}
			}
			return nil
		},
	}
	show.Flags().IntVar(&days, "days", 30, "Maximum number of UTC days to return")
	show.Flags().BoolVar(&asJSON, "json", false, "Emit JSON")

	var seedDays int
	seed := &cobra.Command{
		Use:   "seed",
		Short: "Write illustrative demo rows into the rollup database",
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := config.ResolveRollupDBPath()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			return rollup.SeedConfig{Path: path, Days: seedDays}.Seed(ctx)
		},
	}
	seed.Flags().IntVar(&seedDays, "days", 7, "Number of UTC days to write")

	ingest := &cobra.Command{
		Use:   "ingest",
		Short: "Scrape Phoenix and HyperDX into the rollup database",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	ingestOnce := &cobra.Command{
		Use:   "once",
		Short: "Run one obs ingest scrape",
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := config.ResolveRollupDBPath()
			if err != nil {
				return err
			}
			store, err := rollup.Config{Path: path, Clock: func() time.Time { return time.Now().UTC() }}.CreateStore()
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()
			ing := rollup.BuildObsIngestFromEnv(store, nil, nil)
			if ing == nil {
				return derrors.New(derrors.CodeNotReady, "polypus rollup ingest once", "set PHOENIX_BASE_URL and/or HYPERDX_BASE_URL")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			defer cancel()
			return ing.ScrapeOnce(ctx)
		},
	}
	ingest.AddCommand(ingestOnce)

	cmd.AddCommand(show, seed, ingest)
	return cmd
}
