package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/store/dynamo"
)

// CreateEvent writes a new event.
func (s *Store) CreateEvent(ctx context.Context, event *domain.Event) error {
	now := time.Now().UTC()
	event.CreatedAt = now
	event.UpdatedAt = now
	event.Version = 1

	if err := event.Validate(); err != nil {
		return err
	}
	if err := event.Normalize(); err != nil {
		return err
	}

	av, err := marshalWithKey(event, dynamo.EventKey(event.ArchiveID, event.ID))
	if err != nil {
		return err
	}
	_, err = s.client.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:           &s.table,
		Item:                av,
		ConditionExpression: aws.String("attribute_not_exists(pk)"),
	})
	if err != nil {
		var failed *types.ConditionalCheckFailedException
		if errors.As(err, &failed) {
			return ErrAlreadyExists
		}
		return fmt.Errorf("create event: %w", err)
	}
	return nil
}

func (s *Store) GetEvent(ctx context.Context, archive domain.ArchiveID, id domain.EventID) (domain.Event, error) {
	out, err := s.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &s.table,
		Key:       keyToAV(dynamo.EventKey(archive, id)),
	})
	if err != nil {
		return domain.Event{}, fmt.Errorf("get event: %w", err)
	}
	if out.Item == nil {
		return domain.Event{}, ErrNotFound
	}

	var event domain.Event
	if err := attributevalue.UnmarshalMap(out.Item, &event); err != nil {
		return domain.Event{}, fmt.Errorf("unmarshal event: %w", err)
	}
	event.ID = id
	event.ArchiveID = archive
	if event.SubjectIDs == nil {
		event.SubjectIDs = []domain.SubjectID{}
	}
	return event, nil
}

// ListEvents returns every event in an archive, oldest first, undated last.
//
// Unpaginated for the same reason as subjects: an archive holds tens or
// hundreds of events, and the timeline and the picker both want all of them.
func (s *Store) ListEvents(ctx context.Context, archive domain.ArchiveID) ([]domain.Event, error) {
	var events []domain.Event
	var startKey map[string]types.AttributeValue

	for {
		out, err := s.client.Query(ctx, &dynamodb.QueryInput{
			TableName:              &s.table,
			KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :prefix)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pk":     &types.AttributeValueMemberS{Value: dynamo.ArchivePK(archive)},
				":prefix": &types.AttributeValueMemberS{Value: dynamo.EventPrefix},
			},
			ExclusiveStartKey: startKey,
		})
		if err != nil {
			return nil, fmt.Errorf("list events: %w", err)
		}

		for _, av := range out.Items {
			var event domain.Event
			if err := attributevalue.UnmarshalMap(av, &event); err != nil {
				return nil, fmt.Errorf("unmarshal event: %w", err)
			}
			sk, err := stringAttr(av, "sk")
			if err != nil {
				return nil, err
			}
			if event.ID, err = dynamo.EventIDFromSK(sk); err != nil {
				return nil, err
			}
			event.ArchiveID = archive
			if event.SubjectIDs == nil {
				event.SubjectIDs = []domain.SubjectID{}
			}
			events = append(events, event)
		}

		if len(out.LastEvaluatedKey) == 0 {
			break
		}
		startKey = out.LastEvaluatedKey
	}

	SortEvents(events)
	if events == nil {
		events = []domain.Event{}
	}
	return events, nil
}

// SortEvents orders events by date, undated ones last, then by title and id
// so the order is total.
func SortEvents(events []domain.Event) {
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		switch {
		case a.DateNorm != nil && b.DateNorm == nil:
			return true
		case a.DateNorm == nil && b.DateNorm != nil:
			return false
		case a.DateNorm != nil && b.DateNorm != nil && a.DateNorm.Sort != b.DateNorm.Sort:
			return a.DateNorm.Sort < b.DateNorm.Sort
		case a.Title != b.Title:
			return a.Title < b.Title
		}
		return a.ID < b.ID
	})
}

func (s *Store) PatchEvent(
	ctx context.Context,
	archive domain.ArchiveID,
	id domain.EventID,
	patch domain.EventPatch,
	ifVersion *int64,
) (domain.Event, error) {
	for attempt := 0; ; attempt++ {
		event, err := s.GetEvent(ctx, archive, id)
		if err != nil {
			return domain.Event{}, err
		}
		if ifVersion != nil && *ifVersion != event.Version {
			return domain.Event{}, ErrVersionConflict
		}

		expected := event.Version
		patch.Apply(&event)
		event.UpdatedAt = time.Now().UTC()
		event.Version = expected + 1

		if err := event.Validate(); err != nil {
			return domain.Event{}, err
		}
		if err := event.Normalize(); err != nil {
			return domain.Event{}, err
		}

		av, err := marshalWithKey(&event, dynamo.EventKey(archive, id))
		if err != nil {
			return domain.Event{}, err
		}
		_, err = s.client.PutItem(ctx, &dynamodb.PutItemInput{
			TableName:           &s.table,
			Item:                av,
			ConditionExpression: aws.String("version = :expected"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":expected": numberAV(expected),
			},
		})
		if err == nil {
			return event, nil
		}

		var failed *types.ConditionalCheckFailedException
		if !errors.As(err, &failed) {
			return domain.Event{}, fmt.Errorf("patch event: %w", err)
		}
		if ifVersion != nil || attempt >= maxConflictRetries {
			return domain.Event{}, ErrVersionConflict
		}
	}
}

// DeleteEvent removes an event and unlinks it from every item that names it,
// spot tags included.
//
// Items are unlinked first. If that stops partway the event is still there
// and the delete can simply be retried; the other order would leave items
// pointing at an event that no longer exists, which is the dangling-copy
// problem item tags already have.
func (s *Store) DeleteEvent(ctx context.Context, archive domain.ArchiveID, id domain.EventID, ifVersion *int64) error {
	event, err := s.GetEvent(ctx, archive, id)
	if err != nil {
		return err
	}
	if ifVersion != nil && *ifVersion != event.Version {
		return ErrVersionConflict
	}

	linked, err := s.FilterSpine(ctx, archive, domain.Filter{EventIDs: []domain.EventID{id}}, true)
	if err != nil {
		return err
	}
	for _, card := range linked {
		_, err := s.mutateItem(ctx, archive, card.ID, nil, func(item *domain.Item) error {
			item.EventIDs = WithoutEvent(item.EventIDs, id)
			// Spot tags pointing at the event go in the same write.
			item.PruneRegions()
			return nil
		})
		if err != nil && !errors.Is(err, ErrNotFound) {
			return fmt.Errorf("unlink event from item %s: %w", card.ID, err)
		}
	}

	input := &dynamodb.DeleteItemInput{
		TableName:           &s.table,
		Key:                 keyToAV(dynamo.EventKey(archive, id)),
		ConditionExpression: aws.String("attribute_exists(pk)"),
	}
	if ifVersion != nil {
		input.ConditionExpression = aws.String("attribute_exists(pk) AND version = :v")
		input.ExpressionAttributeValues = map[string]types.AttributeValue{":v": numberAV(*ifVersion)}
	}
	if _, err := s.client.DeleteItem(ctx, input); err != nil {
		var failed *types.ConditionalCheckFailedException
		if errors.As(err, &failed) {
			if ifVersion != nil {
				return ErrVersionConflict
			}
			return ErrNotFound
		}
		return fmt.Errorf("delete event: %w", err)
	}
	return nil
}

// WithoutEvent returns ids with one event removed.
func WithoutEvent(ids []domain.EventID, drop domain.EventID) []domain.EventID {
	out := make([]domain.EventID, 0, len(ids))
	for _, id := range ids {
		if id != drop {
			out = append(out, id)
		}
	}
	return out
}
