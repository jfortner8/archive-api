// Package derivation turns one original in S3 into its stored derivatives
// and records them on the item.
//
// Shared by the derive Lambda, which runs it when an upload lands, and by
// cmd/rederive, which runs it again over files already stored - so the two
// cannot disagree about keys, sizes or what gets recorded.
package derivation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/media"
	"github.com/jfortner8/archive-api/internal/store"
)

// Runner holds what deriving needs.
type Runner struct {
	S3     *s3.Client
	Store  *store.Store
	Bucket string
}

// Run derives one original, identified by its S3 key.
func (r *Runner) Run(ctx context.Context, key string) error {
	archiveID, itemID, fileID, err := media.ParseOriginalKey(key)
	if err != nil {
		return err
	}

	archive := domain.ArchiveID(archiveID)
	item := domain.ItemID(itemID)
	file := domain.FileID(fileID)

	original, err := r.S3.GetObject(ctx, &s3.GetObjectInput{
		Bucket: &r.Bucket,
		Key:    &key,
	})
	if err != nil {
		return fmt.Errorf("get original: %w", err)
	}
	defer original.Body.Close()

	// Only images get derivatives. Checking the type first keeps a tape
	// capture of several gigabytes from being read into memory just to
	// learn that it doesn't decode as a picture.
	var dims media.Dimensions
	var rendered map[string][]byte
	if ct := aws.ToString(original.ContentType); ct != "" && !strings.HasPrefix(strings.ToLower(ct), "image/") {
		err = &media.ErrUnsupportedFormat{Reason: "not an image: " + ct}
	} else {
		dims, rendered, err = media.Derive(original.Body)
	}
	if err != nil {
		var unsupported *media.ErrUnsupportedFormat
		if errors.As(err, &unsupported) {
			// Not a failure of this item so much as of this format. The
			// original stays downloadable and the gallery serves it
			// full-size; marking it failed is how the client knows no
			// thumbnail is ever coming, as opposed to not yet.
			slog.Warn("no derivatives for this format",
				"key", key, "reason", unsupported.Reason)
			_, markErr := r.Store.SetFileDerivatives(
				ctx, archive, item, file, 0, 0, nil, domain.FileStatusFailed)
			return markErr
		}
		return err
	}

	variants := make([]domain.FileVariant, 0, len(rendered))
	for _, size := range media.Ladder() {
		encoded, ok := rendered[size.Name]
		if !ok {
			continue
		}

		variantKey := media.DerivedKey(archiveID, itemID, fileID, size.Name)
		if _, err := r.S3.PutObject(ctx, &s3.PutObjectInput{
			Bucket:      &r.Bucket,
			Key:         &variantKey,
			Body:        bytes.NewReader(encoded),
			ContentType: aws.String("image/jpeg"),
			// Derivatives are immutable: a replaced file gets a new file id
			// and therefore a new key. The one exception is cmd/rederive
			// rewriting a sideways rung in place; clients only ever reach
			// these through presigned URLs, which change with every
			// response, so no cache serves the old bytes under the new URL.
			CacheControl: aws.String("public, max-age=31536000, immutable"),
		}); err != nil {
			return fmt.Errorf("put %s variant: %w", size.Name, err)
		}

		// Recomputed from the original's size rather than by decoding the
		// JPEG just encoded; both use the same fit, so they agree.
		width, height := media.Fit(dims, size.MaxEdge)
		variants = append(variants, domain.FileVariant{
			Name:   size.Name,
			Key:    variantKey,
			Width:  width,
			Height: height,
			Bytes:  int64(len(encoded)),
		})
	}

	if _, err := r.Store.SetFileDerivatives(
		ctx, archive, item, file, dims.Width, dims.Height, variants, domain.FileStatusReady,
	); err != nil {
		// The objects are already in S3. Leaving them is harmless - they are
		// unreferenced and a lifecycle rule will not miss them - whereas
		// failing loudly here gets the notification redelivered, which is
		// what we want: the write is the part that matters.
		return fmt.Errorf("record derivatives: %w", err)
	}

	slog.Info("derived",
		"key", key,
		"original", fmt.Sprintf("%dx%d", dims.Width, dims.Height),
		"variants", len(variants),
	)
	return nil
}

// exifWindow is how much of an original Orientation reads. A JPEG's EXIF
// block is one APP1 segment, at most 64 KiB, and comes before the image
// data; a TIFF's first IFD is near the start in practice.
const exifWindow = 128 << 10

// Orientation reads just the head of an original and returns its EXIF
// orientation, so a re-derive pass can find the sideways files without
// downloading every scan in full.
func (r *Runner) Orientation(ctx context.Context, key string) (media.Orientation, error) {
	out, err := r.S3.GetObject(ctx, &s3.GetObjectInput{
		Bucket: &r.Bucket,
		Key:    &key,
		Range:  aws.String(fmt.Sprintf("bytes=0-%d", exifWindow-1)),
	})
	if err != nil {
		return 0, fmt.Errorf("get original head: %w", err)
	}
	defer out.Body.Close()
	head, err := io.ReadAll(out.Body)
	if err != nil {
		return 0, fmt.Errorf("read original head: %w", err)
	}
	return media.ReadOrientation(head), nil
}
