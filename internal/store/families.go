package store

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/store/dynamo"
)

// ListFamilies returns every connected component of an archive's subject
// graph, with its names.
//
// Three queries and a union-find, every time. Nothing about a family is
// cached or stored except its name, so there is nothing to keep in step when
// an edge is added or removed - the same trade LoadGraph makes, for the same
// reason: an archive's whole graph is a few hundred kilobytes.
func (s *Store) ListFamilies(ctx context.Context, archive domain.ArchiveID) ([]domain.Family, error) {
	subjects, relationships, names, err := s.loadFamilyInputs(ctx, archive)
	if err != nil {
		return nil, err
	}
	return domain.BuildFamilies(subjects, relationships, names), nil
}

// SetFamilyName names the family containing subject, collapsing any names it
// already has into this one.
//
// An existing primary name is renamed in place, keeping its anchor, so the
// family's id does not move under a client that is looking at it. Its other
// names are deleted in the same transaction. A family with no name gets one
// anchored on the subject it was addressed through.
func (s *Store) SetFamilyName(ctx context.Context, archive domain.ArchiveID, subject domain.SubjectID, name string) (domain.Family, error) {
	name, err := domain.NormalizeFamilyName(name)
	if err != nil {
		return domain.Family{}, err
	}

	family, err := s.familyOf(ctx, archive, subject)
	if err != nil {
		return domain.Family{}, err
	}

	now := time.Now().UTC()
	var primary domain.FamilyName
	if family.Name != nil {
		primary = *family.Name
		primary.Name = name
		primary.UpdatedAt = now
	} else {
		primary = domain.FamilyName{
			ID:              domain.NewFamilyNameID(),
			ArchiveID:       archive,
			AnchorSubjectID: subject,
			Name:            name,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
	}

	put, err := s.putFamilyNameWrite(&primary)
	if err != nil {
		return domain.Family{}, err
	}
	writes := []types.TransactWriteItem{put}
	for _, other := range family.OtherNames {
		writes = append(writes, s.deleteFamilyNameWrite(archive, other.ID))
	}
	if err := s.writeAll(ctx, writes); err != nil {
		return domain.Family{}, fmt.Errorf("set family name: %w", err)
	}

	family.Name = &primary
	family.OtherNames = nil
	family.ID = primary.AnchorSubjectID
	return family, nil
}

// DeleteFamilyName removes every name the family containing subject has.
// A family that has none is already in the requested state.
func (s *Store) DeleteFamilyName(ctx context.Context, archive domain.ArchiveID, subject domain.SubjectID) error {
	family, err := s.familyOf(ctx, archive, subject)
	if err != nil {
		return err
	}

	var writes []types.TransactWriteItem
	for _, name := range family.Names() {
		writes = append(writes, s.deleteFamilyNameWrite(archive, name.ID))
	}
	if err := s.writeAll(ctx, writes); err != nil {
		return fmt.Errorf("delete family name: %w", err)
	}
	return nil
}

// ListFamilyNames returns every stored name in an archive, whether or not
// its anchor still exists.
func (s *Store) ListFamilyNames(ctx context.Context, archive domain.ArchiveID) ([]domain.FamilyName, error) {
	var names []domain.FamilyName
	var startKey map[string]types.AttributeValue

	for {
		out, err := s.client.Query(ctx, &dynamodb.QueryInput{
			TableName:              &s.table,
			KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :prefix)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pk":     &types.AttributeValueMemberS{Value: dynamo.ArchivePK(archive)},
				":prefix": &types.AttributeValueMemberS{Value: dynamo.FamilyNamePrefix},
			},
			ExclusiveStartKey: startKey,
		})
		if err != nil {
			return nil, fmt.Errorf("list family names: %w", err)
		}

		for _, av := range out.Items {
			var name domain.FamilyName
			if err := attributevalue.UnmarshalMap(av, &name); err != nil {
				return nil, fmt.Errorf("unmarshal family name: %w", err)
			}
			sk, err := stringAttr(av, "sk")
			if err != nil {
				return nil, err
			}
			if name.ID, err = dynamo.FamilyNameIDFromSK(sk); err != nil {
				return nil, err
			}
			name.ArchiveID = archive
			names = append(names, name)
		}

		if len(out.LastEvaluatedKey) == 0 {
			break
		}
		startKey = out.LastEvaluatedKey
	}

	if names == nil {
		names = []domain.FamilyName{}
	}
	return names, nil
}

// reanchorWrites returns the writes that keep names anchored on a subject
// about to be deleted from disappearing with it: each moves to a neighbour
// in the largest part of the family left behind, or is deleted if the
// subject had no neighbours. They join the subject's own delete transaction,
// so the name cannot end up pointing at nothing.
func (s *Store) reanchorWrites(
	ctx context.Context,
	archive domain.ArchiveID,
	deleted domain.SubjectID,
	relationships []domain.Relationship,
) ([]types.TransactWriteItem, error) {
	names, err := s.ListFamilyNames(ctx, archive)
	if err != nil {
		return nil, err
	}
	var anchored []domain.FamilyName
	for _, name := range names {
		if name.AnchorSubjectID == deleted {
			anchored = append(anchored, name)
		}
	}
	if len(anchored) == 0 {
		return nil, nil
	}

	subjects, err := s.ListSubjects(ctx, archive, "")
	if err != nil {
		return nil, err
	}
	target, ok := domain.ReanchorTarget(deleted, subjectIDs(subjects), relationships)

	now := time.Now().UTC()
	var writes []types.TransactWriteItem
	for i := range anchored {
		if !ok {
			writes = append(writes, s.deleteFamilyNameWrite(archive, anchored[i].ID))
			continue
		}
		anchored[i].AnchorSubjectID = target
		anchored[i].UpdatedAt = now
		put, err := s.putFamilyNameWrite(&anchored[i])
		if err != nil {
			return nil, err
		}
		writes = append(writes, put)
	}
	return writes, nil
}

func (s *Store) familyOf(ctx context.Context, archive domain.ArchiveID, subject domain.SubjectID) (domain.Family, error) {
	families, err := s.ListFamilies(ctx, archive)
	if err != nil {
		return domain.Family{}, err
	}
	family, ok := domain.FamilyOf(families, subject)
	if !ok {
		return domain.Family{}, ErrNotFound
	}
	return family, nil
}

func (s *Store) loadFamilyInputs(ctx context.Context, archive domain.ArchiveID) (
	[]domain.SubjectID, []domain.Relationship, []domain.FamilyName, error,
) {
	subjects, err := s.ListSubjects(ctx, archive, "")
	if err != nil {
		return nil, nil, nil, err
	}
	relationships, err := s.ListRelationships(ctx, archive)
	if err != nil {
		return nil, nil, nil, err
	}
	names, err := s.ListFamilyNames(ctx, archive)
	if err != nil {
		return nil, nil, nil, err
	}
	return subjectIDs(subjects), relationships, names, nil
}

func (s *Store) putFamilyNameWrite(name *domain.FamilyName) (types.TransactWriteItem, error) {
	av, err := marshalWithKey(name, dynamo.FamilyNameKey(name.ArchiveID, name.ID))
	if err != nil {
		return types.TransactWriteItem{}, err
	}
	return types.TransactWriteItem{Put: &types.Put{TableName: &s.table, Item: av}}, nil
}

func (s *Store) deleteFamilyNameWrite(archive domain.ArchiveID, id domain.FamilyNameID) types.TransactWriteItem {
	return types.TransactWriteItem{Delete: &types.Delete{
		TableName: &s.table,
		Key:       keyToAV(dynamo.FamilyNameKey(archive, id)),
	}}
}

// writeAll applies a handful of unconditional writes atomically, skipping the
// transaction when there is only one.
func (s *Store) writeAll(ctx context.Context, writes []types.TransactWriteItem) error {
	switch {
	case len(writes) == 0:
		return nil
	case len(writes) == 1 && writes[0].Put != nil:
		_, err := s.client.PutItem(ctx, &dynamodb.PutItemInput{TableName: writes[0].Put.TableName, Item: writes[0].Put.Item})
		return err
	case len(writes) == 1 && writes[0].Delete != nil:
		_, err := s.client.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: writes[0].Delete.TableName, Key: writes[0].Delete.Key})
		return err
	case len(writes) > 100:
		return fmt.Errorf("too many writes for one transaction (%d)", len(writes))
	}
	_, err := s.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: writes})
	return err
}

func subjectIDs(subjects []domain.Subject) []domain.SubjectID {
	ids := make([]domain.SubjectID, len(subjects))
	for i := range subjects {
		ids[i] = subjects[i].ID
	}
	return ids
}
