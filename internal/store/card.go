package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/store/dynamo"
)

// cardAttr is the attribute holding an item's whole card as one map.
//
// It exists because of how a secondary index chooses what to carry. An
// INCLUDE projection lists attributes by name, DynamoDB caps that list at 20,
// and changing it means deleting and rebuilding the index - which is exactly
// how adding `needsReview` once took the spine down. With the card as a
// single attribute, gsi2 projects just this one name forever: a new card
// field is a code change, never an index change.
//
// Nothing filters on the card inside DynamoDB (see Spine), so nesting it
// costs nothing.
const cardAttr = "card"

// versionAttr is the top-level copy of the card's version, which every
// conditional write tests. It is the only card field also stored outside
// the map.
const versionAttr = "version"

// batchGetLimit is DynamoDB's cap on keys per BatchGetItem.
const batchGetLimit = 100

// fillMissingCards repairs spine rows that have no card map, by reading those
// items from the base table.
//
// gsi2 only carries `card`, so a row for an item written before the map
// existed reaches here with nothing but its keys. Reading the base item
// recovers the card from the flat attributes. Production was backfilled on
// 2026-12-11, so this should find nothing; it stays as a guard for an item
// restored from a point-in-time backup older than that.
func (s *Store) fillMissingCards(ctx context.Context, rows []map[string]types.AttributeValue) error {
	var missing []int
	for i, av := range rows {
		if _, ok := av[cardAttr]; !ok {
			missing = append(missing, i)
		}
	}

	for start := 0; start < len(missing); start += batchGetLimit {
		end := min(start+batchGetLimit, len(missing))
		chunk := missing[start:end]

		byKey := make(map[string]int, len(chunk))
		keys := make([]map[string]types.AttributeValue, 0, len(chunk))
		for _, i := range chunk {
			pk, err := stringAttr(rows[i], "pk")
			if err != nil {
				return err
			}
			sk, err := stringAttr(rows[i], "sk")
			if err != nil {
				return err
			}
			byKey[pk+"\x00"+sk] = i
			keys = append(keys, map[string]types.AttributeValue{
				"pk": &types.AttributeValueMemberS{Value: pk},
				"sk": &types.AttributeValueMemberS{Value: sk},
			})
		}

		request := map[string]types.KeysAndAttributes{s.table: {Keys: keys}}
		for len(request) > 0 {
			out, err := s.client.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{RequestItems: request})
			if err != nil {
				return fmt.Errorf("read items missing a card: %w", err)
			}
			for _, av := range out.Responses[s.table] {
				pk, _ := stringAttr(av, "pk")
				sk, _ := stringAttr(av, "sk")
				if i, ok := byKey[pk+"\x00"+sk]; ok {
					rows[i] = av
				}
			}
			request = out.UnprocessedKeys
		}
	}
	return nil
}

// BackfillResult reports what BackfillCards did.
type BackfillResult struct {
	Scanned   int
	Rewritten int
	// Skipped items changed underneath the backfill. Each such write went
	// through marshalItem, so it already carries a card.
	Skipped int
}

// BackfillCards gives every item written before the card map existed one,
// so gsi2 can serve it without fillMissingCards' extra read.
//
// A one-off migration run from a workstation, not from the API: it Scans,
// which the API's role deliberately cannot do. Each item is rewritten exactly
// as read - same version, same updatedAt - because the layout changed, not
// the content, so no client's ETag should move.
func (s *Store) BackfillCards(ctx context.Context, dryRun bool) (BackfillResult, error) {
	var (
		result   BackfillResult
		startKey map[string]types.AttributeValue
	)

	for {
		out, err := s.client.Scan(ctx, &dynamodb.ScanInput{
			TableName:        &s.table,
			FilterExpression: aws.String("begins_with(sk, :item) AND attribute_not_exists(#card)"),
			ExpressionAttributeNames: map[string]string{
				"#card": cardAttr,
			},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":item": &types.AttributeValueMemberS{Value: "ITEM#"},
			},
			ExclusiveStartKey: startKey,
		})
		if err != nil {
			return result, fmt.Errorf("scan for items without a card: %w", err)
		}

		for _, av := range out.Items {
			result.Scanned++
			item, err := unmarshalItem(av)
			if err != nil {
				return result, err
			}
			if dryRun {
				result.Rewritten++
				continue
			}

			next, err := marshalItem(&item)
			if err != nil {
				return result, err
			}
			_, err = s.client.PutItem(ctx, &dynamodb.PutItemInput{
				TableName:           &s.table,
				Item:                next,
				ConditionExpression: aws.String("version = :v AND attribute_not_exists(#card)"),
				ExpressionAttributeNames: map[string]string{
					"#card": cardAttr,
				},
				ExpressionAttributeValues: map[string]types.AttributeValue{
					":v": numberAV(item.Version),
				},
			})
			var failed *types.ConditionalCheckFailedException
			switch {
			case errors.As(err, &failed):
				result.Skipped++
			case err != nil:
				return result, fmt.Errorf("rewrite item %s: %w", item.ID, err)
			default:
				result.Rewritten++
			}
		}

		if len(out.LastEvaluatedKey) == 0 {
			return result, nil
		}
		startKey = out.LastEvaluatedKey
	}
}

// EachItem calls fn with every item in the table, across every archive.
//
// For one-off maintenance run from a workstation (cmd/rederive), never from
// the API: it Scans, which the API's role deliberately cannot do. Stops at
// the first error fn returns.
func (s *Store) EachItem(ctx context.Context, fn func(domain.Item) error) error {
	var startKey map[string]types.AttributeValue
	for {
		out, err := s.client.Scan(ctx, &dynamodb.ScanInput{
			TableName:        &s.table,
			FilterExpression: aws.String("begins_with(sk, :item)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":item": &types.AttributeValueMemberS{Value: dynamo.ItemPrefix},
			},
			ExclusiveStartKey: startKey,
		})
		if err != nil {
			return fmt.Errorf("scan items: %w", err)
		}
		for _, av := range out.Items {
			item, err := unmarshalItem(av)
			if err != nil {
				return err
			}
			if err := fn(item); err != nil {
				return err
			}
		}
		if len(out.LastEvaluatedKey) == 0 {
			return nil
		}
		startKey = out.LastEvaluatedKey
	}
}
