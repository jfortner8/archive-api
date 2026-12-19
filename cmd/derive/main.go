// Command derive generates thumbnails when a file lands in S3.
//
// It is triggered by an ObjectCreated notification on the originals/ prefix
// rather than called by the API, which keeps a 20-megapixel scan from being
// resized inside a request someone is waiting on. The notification is also
// the only commit signal that matters: a file is real once its bytes are in
// S3, whatever the client did or did not get around to confirming.
package main

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"

	"github.com/jfortner8/archive-api/internal/awsclients"
	"github.com/jfortner8/archive-api/internal/config"
	"github.com/jfortner8/archive-api/internal/derivation"
	"github.com/jfortner8/archive-api/internal/domain/itemtypes"
	"github.com/jfortner8/archive-api/internal/domain/subjecttypes"
	"github.com/jfortner8/archive-api/internal/store"
)

type deriver struct {
	runner *derivation.Runner
}

func main() {
	ctx := context.Background()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "error", err)
		os.Exit(1)
	}

	clients, err := awsclients.New(ctx, cfg)
	if err != nil {
		slog.Error("aws clients", "error", err)
		os.Exit(1)
	}

	d := &deriver{runner: &derivation.Runner{
		S3:     clients.S3,
		Store:  store.New(clients.Dynamo, cfg.DynamoTable, itemtypes.Default, subjecttypes.Default),
		Bucket: cfg.S3Bucket,
	}}

	lambda.Start(d.handle)
}

func (d *deriver) handle(ctx context.Context, event events.S3Event) error {
	for _, record := range event.Records {
		key := record.S3.Object.URLDecodedKey
		if key == "" {
			key = record.S3.Object.Key
		}

		// The notification is scoped to originals/ in Terraform, but checking
		// again here is what guarantees the function cannot be made to
		// consume its own output - a derivative landing back on this handler
		// would recurse without bound.
		if !strings.HasPrefix(key, "originals/") {
			slog.Info("ignoring an object outside originals/", "key", key)
			continue
		}

		if err := d.runner.Run(ctx, key); err != nil {
			// One bad object must not fail the batch and have S3 redeliver
			// every sibling with it. The record is marked failed, which is
			// what the client renders a placeholder from.
			slog.Error("deriving", "error", err, "key", key)
		}
	}
	return nil
}
