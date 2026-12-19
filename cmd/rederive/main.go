// Command rederive re-runs the derivative pipeline over image files already
// stored, so derivatives made before the EXIF orientation fix are rendered
// upright and their files record their displayed width and height.
//
// Run once after deploying the fix, from a workstation with credentials that
// can Scan the table and read and write the bucket - the API's role
// deliberately cannot Scan:
//
//	go run ./cmd/rederive -table archive -bucket <bucket> -dry-run
//	go run ./cmd/rederive -table archive -bucket <bucket>
//
// By default only originals whose EXIF orientation is not "normal" are
// re-derived: every other file's derivatives were already right, and
// rewriting them would only churn S3 and bump item versions. -all re-derives
// every image. Safe to re-run: each write goes through the same conditional
// item update the derive Lambda uses.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/jfortner8/archive-api/internal/awsclients"
	"github.com/jfortner8/archive-api/internal/config"
	"github.com/jfortner8/archive-api/internal/derivation"
	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/domain/itemtypes"
	"github.com/jfortner8/archive-api/internal/domain/subjecttypes"
	"github.com/jfortner8/archive-api/internal/media"
	"github.com/jfortner8/archive-api/internal/store"
)

func main() {
	table := flag.String("table", "", "DynamoDB table name (required)")
	bucket := flag.String("bucket", "", "S3 bucket holding the originals (required)")
	region := flag.String("region", "us-east-1", "AWS region")
	dryRun := flag.Bool("dry-run", false, "report what would be re-derived without writing")
	all := flag.Bool("all", false, "re-derive every image, not only the ones stored sideways")
	s3Endpoint := flag.String("s3-endpoint", "", "S3 endpoint override, for a local MinIO")
	dynamoEndpoint := flag.String("dynamo-endpoint", "", "DynamoDB endpoint override, for DynamoDB Local")
	flag.Parse()

	if *table == "" || *bucket == "" {
		fmt.Fprintln(os.Stderr, "-table and -bucket are required")
		os.Exit(2)
	}

	ctx := context.Background()
	clients, err := awsclients.New(ctx, config.Config{
		AWSRegion:      *region,
		S3Endpoint:     *s3Endpoint,
		DynamoEndpoint: *dynamoEndpoint,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "aws clients:", err)
		os.Exit(1)
	}

	runner := &derivation.Runner{
		S3:     clients.S3,
		Store:  store.New(clients.Dynamo, *table, itemtypes.Default, subjecttypes.Default),
		Bucket: *bucket,
	}

	var images, rotated, done, failed int
	err = runner.Store.EachItem(ctx, func(item domain.Item) error {
		for _, f := range item.Files {
			if f.Key == "" || !strings.HasPrefix(strings.ToLower(f.ContentType), "image/") {
				continue
			}
			images++

			if !*all {
				o, err := runner.Orientation(ctx, f.Key)
				if err != nil {
					fmt.Fprintf(os.Stderr, "%s: %v\n", f.Key, err)
					failed++
					continue
				}
				if o == media.OrientationNormal {
					continue
				}
				rotated++
			}

			if *dryRun {
				fmt.Printf("would re-derive %s\n", f.Key)
				continue
			}
			// One bad file must not stop the pass; it is reported and counted.
			if err := runner.Run(ctx, f.Key); err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", f.Key, err)
				failed++
				continue
			}
			done++
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "rederive:", err)
		os.Exit(1)
	}

	if *all {
		fmt.Printf("found %d images; ", images)
	} else {
		fmt.Printf("found %d images, %d stored sideways; ", images, rotated)
	}
	verb := "re-derived"
	if *dryRun {
		verb = "dry run, wrote nothing"
		fmt.Printf("%s; %d failed\n", verb, failed)
	} else {
		fmt.Printf("%s %d; %d failed\n", verb, done, failed)
	}
	if failed > 0 {
		os.Exit(1)
	}
}
