// Command backfill-cards gives every item written before the card map
// existed its `card` attribute, so the spine index (gsi2) can serve it
// directly instead of falling back to a base-table read.
//
// Run once from a workstation with credentials that can Scan the table - the
// API's role deliberately cannot:
//
//	go run ./cmd/backfill-cards -table archive -dry-run
//	go run ./cmd/backfill-cards -table archive
//
// Safe to re-run: it only touches items with no card, and each write is
// conditional on the item being unchanged since it was read.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/jfortner8/archive-api/internal/domain/itemtypes"
	"github.com/jfortner8/archive-api/internal/domain/subjecttypes"
	"github.com/jfortner8/archive-api/internal/store"
)

func main() {
	table := flag.String("table", "", "DynamoDB table name (required)")
	region := flag.String("region", "us-east-1", "AWS region")
	dryRun := flag.Bool("dry-run", false, "count the items that need a card without writing")
	flag.Parse()

	if *table == "" {
		fmt.Fprintln(os.Stderr, "-table is required")
		os.Exit(2)
	}

	ctx := context.Background()
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(*region))
	if err != nil {
		fmt.Fprintln(os.Stderr, "aws config:", err)
		os.Exit(1)
	}

	s := store.New(dynamodb.NewFromConfig(cfg), *table, itemtypes.Default, subjecttypes.Default)
	result, err := s.BackfillCards(ctx, *dryRun)
	if err != nil {
		fmt.Fprintln(os.Stderr, "backfill:", err)
		os.Exit(1)
	}

	verb := "rewrote"
	if *dryRun {
		verb = "would rewrite"
	}
	fmt.Printf("found %d items without a card; %s %d; skipped %d changed meanwhile\n",
		result.Scanned, verb, result.Rewritten, result.Skipped)
}
