package httpapi

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jfortner8/archive-api/internal/authtoken"
	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/domain/itemtypes"
	"github.com/jfortner8/archive-api/internal/domain/subjecttypes"
	"github.com/jfortner8/archive-api/internal/store"
	"github.com/jfortner8/archive-api/internal/store/dynamo"
)

// fakeStore is an in-memory stand-in for the data layer.
//
// It re-implements archive scoping rather than ignoring it, because the
// scoping rules are exactly what these tests are checking: a fake that let
// every archive see every item would make the cross-archive tests pass
// without proving anything.
type fakeStore struct {
	mu sync.Mutex

	archives map[domain.ArchiveID]domain.Archive
	members  map[domain.ArchiveID]map[domain.AccountID]domain.Member
	items    map[domain.ArchiveID]map[domain.ItemID]domain.Item
	subjects map[domain.ArchiveID]map[domain.SubjectID]domain.Subject
	rels     map[domain.ArchiveID]map[domain.RelID]domain.Relationship
	events   map[domain.ArchiveID]map[domain.EventID]domain.Event
	famNames map[domain.ArchiveID]map[domain.FamilyNameID]domain.FamilyName

	// ticks makes name creation times strictly increasing, so which of two
	// names is older never depends on the clock's resolution.
	ticks int

	types *itemtypes.Registry
	kinds *subjecttypes.Registry

	// failNextWith, when set, is returned by the next store call. Used to
	// check how handlers map store errors onto responses.
	failNextWith error

	// lastQuery is the most recent list query, so a test can assert what the
	// handler parsed out of a query string rather than inferring it from the
	// cards that came back.
	lastQuery store.ListQuery
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		archives: map[domain.ArchiveID]domain.Archive{},
		members:  map[domain.ArchiveID]map[domain.AccountID]domain.Member{},
		items:    map[domain.ArchiveID]map[domain.ItemID]domain.Item{},
		subjects: map[domain.ArchiveID]map[domain.SubjectID]domain.Subject{},
		rels:     map[domain.ArchiveID]map[domain.RelID]domain.Relationship{},
		events:   map[domain.ArchiveID]map[domain.EventID]domain.Event{},
		famNames: map[domain.ArchiveID]map[domain.FamilyNameID]domain.FamilyName{},
		types:    itemtypes.Default,
		kinds:    subjecttypes.Default,
	}
}

func (f *fakeStore) take() error {
	err := f.failNextWith
	f.failNextWith = nil
	return err
}

func (f *fakeStore) seedArchive(id domain.ArchiveID, name string, owner domain.AccountID, role domain.Role) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.archives[id] = domain.Archive{ID: id, Name: name, CreatedBy: owner, Version: 1}
	if f.members[id] == nil {
		f.members[id] = map[domain.AccountID]domain.Member{}
	}
	f.members[id][owner] = domain.Member{ArchiveID: id, AccountID: owner, Role: role}
	if f.items[id] == nil {
		f.items[id] = map[domain.ItemID]domain.Item{}
	}
}

func (f *fakeStore) seedItem(archive domain.ArchiveID, item domain.Item) domain.Item {
	f.mu.Lock()
	defer f.mu.Unlock()

	item.ArchiveID = archive
	if item.ID == "" {
		item.ID = domain.NewItemID()
	}
	if item.Version == 0 {
		item.Version = 1
	}
	_ = item.Normalize(f.types)
	if f.items[archive] == nil {
		f.items[archive] = map[domain.ItemID]domain.Item{}
	}
	f.items[archive][item.ID] = item
	return item
}

func (f *fakeStore) CreateItem(_ context.Context, item *domain.Item) error {
	if err := f.take(); err != nil {
		return err
	}
	if err := item.Validate(f.types); err != nil {
		return err
	}
	if err := item.Normalize(f.types); err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	item.Version = 1
	if f.items[item.ArchiveID] == nil {
		f.items[item.ArchiveID] = map[domain.ItemID]domain.Item{}
	}
	f.items[item.ArchiveID][item.ID] = *item
	return nil
}

func (f *fakeStore) GetItem(_ context.Context, archive domain.ArchiveID, id domain.ItemID) (domain.Item, error) {
	if err := f.take(); err != nil {
		return domain.Item{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	item, ok := f.items[archive][id]
	if !ok {
		return domain.Item{}, store.ErrNotFound
	}
	return item, nil
}

// Spine orders by the real index sort key rather than something convenient,
// because store.Paginate seeks by that key: a fake ordered by title would
// page against one ordering and seek against another, skipping rows.
func (f *fakeStore) Spine(_ context.Context, archive domain.ArchiveID, ascending bool) ([]domain.ItemCard, error) {
	if err := f.take(); err != nil {
		return nil, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	cards := make([]domain.ItemCard, 0, len(f.items[archive]))
	for _, item := range f.items[archive] {
		cards = append(cards, item.ItemCard)
	}
	sort.Slice(cards, func(i, j int) bool {
		a, b := dynamo.ItemIndexSK(&cards[i]), dynamo.ItemIndexSK(&cards[j])
		if ascending {
			return a < b
		}
		return a > b
	})
	return cards, nil
}

func (f *fakeStore) FilterSpine(ctx context.Context, archive domain.ArchiveID, filter domain.Filter, ascending bool) ([]domain.ItemCard, error) {
	cards, err := f.Spine(ctx, archive, ascending)
	if err != nil {
		return nil, err
	}
	kept := make([]domain.ItemCard, 0, len(cards))
	for i := range cards {
		if filter.Matches(&cards[i]) {
			kept = append(kept, cards[i])
		}
	}
	return kept, nil
}

// ListItems pages with the real store's own Paginate, so cursors handed out
// here are the production encoding and a handler test walking pages exercises
// the real cursor validation rather than a lookalike.
func (f *fakeStore) ListItems(ctx context.Context, archive domain.ArchiveID, q store.ListQuery) (store.ItemPage, error) {
	f.mu.Lock()
	f.lastQuery = q
	f.mu.Unlock()

	matching, err := f.FilterSpine(ctx, archive, q.Filter, q.Ascending)
	if err != nil {
		return store.ItemPage{}, err
	}
	return store.Paginate(matching, q)
}

func (f *fakeStore) PatchItem(ctx context.Context, archive domain.ArchiveID, id domain.ItemID, patch domain.ItemPatch, ifVersion *int64) (domain.Item, error) {
	if err := f.take(); err != nil {
		return domain.Item{}, err
	}

	item, err := f.GetItem(ctx, archive, id)
	if err != nil {
		return domain.Item{}, err
	}
	if ifVersion != nil && *ifVersion != item.Version {
		return domain.Item{}, store.ErrVersionConflict
	}

	patch.Apply(&item)
	item.Version++
	if err := item.Validate(f.types); err != nil {
		return domain.Item{}, err
	}
	if err := item.Normalize(f.types); err != nil {
		return domain.Item{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[archive][id] = item
	return item, nil
}

func (f *fakeStore) DeleteItem(ctx context.Context, archive domain.ArchiveID, id domain.ItemID, ifVersion *int64) error {
	if err := f.take(); err != nil {
		return err
	}
	item, err := f.GetItem(ctx, archive, id)
	if err != nil {
		return err
	}
	if ifVersion != nil && *ifVersion != item.Version {
		return store.ErrVersionConflict
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.items[archive], id)
	return nil
}

func (f *fakeStore) AppendFile(ctx context.Context, archive domain.ArchiveID, id domain.ItemID, file domain.File) (domain.Item, error) {
	if err := f.take(); err != nil {
		return domain.Item{}, err
	}
	item, err := f.GetItem(ctx, archive, id)
	if err != nil {
		return domain.Item{}, err
	}

	for _, existing := range item.Files {
		if existing.ID == file.ID {
			return item, nil
		}
	}
	item.Files = append(item.Files, file)
	item.Version++
	if err := item.Validate(f.types); err != nil {
		return domain.Item{}, err
	}
	if err := item.Normalize(f.types); err != nil {
		return domain.Item{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[archive][id] = item
	return item, nil
}

func (f *fakeStore) DeleteFile(ctx context.Context, archive domain.ArchiveID, id domain.ItemID, fileID domain.FileID, ifVersion *int64) (domain.Item, error) {
	item, err := f.GetItem(ctx, archive, id)
	if err != nil {
		return domain.Item{}, err
	}
	if ifVersion != nil && *ifVersion != item.Version {
		return domain.Item{}, store.ErrVersionConflict
	}

	for idx, existing := range item.Files {
		if existing.ID == fileID {
			item.Files = append(item.Files[:idx:idx], item.Files[idx+1:]...)
			item.PruneRegions()
			item.Version++
			_ = item.Normalize(f.types)

			f.mu.Lock()
			defer f.mu.Unlock()
			f.items[archive][id] = item
			return item, nil
		}
	}
	return domain.Item{}, store.ErrNotFound
}

func (f *fakeStore) LabelFile(ctx context.Context, archive domain.ArchiveID, id domain.ItemID, fileID domain.FileID, label string, ifVersion *int64) (domain.Item, error) {
	item, err := f.GetItem(ctx, archive, id)
	if err != nil {
		return domain.Item{}, err
	}
	if ifVersion != nil && *ifVersion != item.Version {
		return domain.Item{}, store.ErrVersionConflict
	}
	for idx := range item.Files {
		if item.Files[idx].ID == fileID {
			files := append([]domain.File(nil), item.Files...)
			files[idx].Label = label
			item.Files = files
			item.Version++
			_ = item.Normalize(f.types)

			f.mu.Lock()
			defer f.mu.Unlock()
			f.items[archive][id] = item
			return item, nil
		}
	}
	return domain.Item{}, store.ErrNotFound
}

func (f *fakeStore) ReorderFiles(ctx context.Context, archive domain.ArchiveID, id domain.ItemID, order []domain.FileID, ifVersion *int64) (domain.Item, error) {
	item, err := f.GetItem(ctx, archive, id)
	if err != nil {
		return domain.Item{}, err
	}
	if ifVersion != nil && *ifVersion != item.Version {
		return domain.Item{}, store.ErrVersionConflict
	}
	if len(order) != len(item.Files) {
		return domain.Item{}, fmt.Errorf("reorder must list all %d files, got %d", len(item.Files), len(order))
	}

	byID := map[domain.FileID]domain.File{}
	for _, file := range item.Files {
		byID[file.ID] = file
	}
	reordered := make([]domain.File, 0, len(order))
	for _, fileID := range order {
		file, ok := byID[fileID]
		if !ok {
			return domain.Item{}, fmt.Errorf("reorder names unknown or duplicate file %q", fileID)
		}
		delete(byID, fileID)
		reordered = append(reordered, file)
	}

	item.Files = reordered
	item.Version++
	_ = item.Normalize(f.types)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[archive][id] = item
	return item, nil
}

func (f *fakeStore) CreateArchive(_ context.Context, name string, owner domain.AccountID, ownerName string) (domain.Archive, error) {
	if err := f.take(); err != nil {
		return domain.Archive{}, err
	}

	archive := domain.Archive{ID: domain.NewArchiveID(), Name: name, CreatedBy: owner, Version: 1}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.archives[archive.ID] = archive
	f.members[archive.ID] = map[domain.AccountID]domain.Member{
		owner: {ArchiveID: archive.ID, AccountID: owner, Role: domain.RoleOwner, DisplayName: ownerName},
	}
	f.items[archive.ID] = map[domain.ItemID]domain.Item{}
	return archive, nil
}

func (f *fakeStore) GetArchive(_ context.Context, id domain.ArchiveID) (domain.Archive, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	archive, ok := f.archives[id]
	if !ok {
		return domain.Archive{}, store.ErrNotFound
	}
	return archive, nil
}

func (f *fakeStore) GetMember(_ context.Context, archive domain.ArchiveID, account domain.AccountID) (domain.Member, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	member, ok := f.members[archive][account]
	if !ok {
		return domain.Member{}, store.ErrNotFound
	}
	return member, nil
}

func (f *fakeStore) ListMembers(_ context.Context, archive domain.ArchiveID) ([]domain.Member, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]domain.Member, 0, len(f.members[archive]))
	for _, member := range f.members[archive] {
		out = append(out, member)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AccountID < out[j].AccountID })
	return out, nil
}

func (f *fakeStore) ListArchivesForAccount(_ context.Context, account domain.AccountID) ([]domain.Member, error) {
	if err := f.take(); err != nil {
		return nil, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	var out []domain.Member
	for archiveID, members := range f.members {
		if member, ok := members[account]; ok {
			member.ArchiveID = archiveID
			out = append(out, member)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ArchiveID < out[j].ArchiveID })
	return out, nil
}

func (f *fakeStore) PutMember(_ context.Context, member domain.Member) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.members[member.ArchiveID] == nil {
		f.members[member.ArchiveID] = map[domain.AccountID]domain.Member{}
	}
	f.members[member.ArchiveID][member.AccountID] = member
	return nil
}

func (f *fakeStore) RemoveMember(_ context.Context, archive domain.ArchiveID, account domain.AccountID) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.members[archive], account)
	return nil
}

// fakePresigner returns a URL derived from the key, so tests can assert which
// object a URL points at without a real S3.
type fakePresigner struct{}

func (fakePresigner) PresignUpload(_ context.Context, key, _ string) (string, error) {
	return "https://s3.test/" + key + "?upload=1", nil
}

func (fakePresigner) PresignDownload(_ context.Context, key string) (string, error) {
	return "https://s3.test/" + key + "?download=1", nil
}

// fakeVerifier maps opaque tokens onto accounts.
type fakeVerifier map[string]domain.AccountID

func (f fakeVerifier) Verify(_ context.Context, token string) (authtoken.Claims, error) {
	account, ok := f[token]
	if !ok {
		return authtoken.Claims{}, authtoken.ErrInvalidToken
	}
	return authtoken.Claims{Sub: string(account)}, nil
}

func keyPrefix(key string) string {
	if idx := strings.LastIndexByte(key, '/'); idx >= 0 {
		return key[:idx]
	}
	return key
}

// The subject half of the fake. Archive scoping is re-implemented rather than
// ignored, for the same reason as the item half: the scoping rules are part
// of what these tests check.

func (f *fakeStore) seedSubject(archive domain.ArchiveID, kind, name string) domain.Subject {
	f.mu.Lock()
	defer f.mu.Unlock()

	subject := domain.Subject{
		ID: domain.NewSubjectID(), ArchiveID: archive,
		Kind: kind, KindVersion: 1, DisplayName: name, Version: 1,
		Aliases: []string{},
	}
	if f.subjects[archive] == nil {
		f.subjects[archive] = map[domain.SubjectID]domain.Subject{}
	}
	f.subjects[archive][subject.ID] = subject
	return subject
}

func (f *fakeStore) CreateSubject(_ context.Context, subject *domain.Subject) error {
	if err := subject.Validate(f.kinds); err != nil {
		return err
	}
	if err := subject.Normalize(f.kinds); err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	subject.Version = 1
	if f.subjects[subject.ArchiveID] == nil {
		f.subjects[subject.ArchiveID] = map[domain.SubjectID]domain.Subject{}
	}
	f.subjects[subject.ArchiveID][subject.ID] = *subject
	return nil
}

func (f *fakeStore) GetSubject(_ context.Context, archive domain.ArchiveID, id domain.SubjectID) (domain.Subject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	subject, ok := f.subjects[archive][id]
	if !ok {
		return domain.Subject{}, store.ErrNotFound
	}
	return subject, nil
}

func (f *fakeStore) ListSubjects(_ context.Context, archive domain.ArchiveID, kind string) ([]domain.Subject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := []domain.Subject{}
	for _, subject := range f.subjects[archive] {
		if kind != "" && subject.Kind != kind {
			continue
		}
		out = append(out, subject)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DisplayName < out[j].DisplayName })
	return out, nil
}

func (f *fakeStore) PatchSubject(ctx context.Context, archive domain.ArchiveID, id domain.SubjectID, patch domain.SubjectPatch, ifVersion *int64) (domain.Subject, error) {
	subject, err := f.GetSubject(ctx, archive, id)
	if err != nil {
		return domain.Subject{}, err
	}
	if ifVersion != nil && *ifVersion != subject.Version {
		return domain.Subject{}, store.ErrVersionConflict
	}

	patch.Apply(&subject)
	subject.Version++
	if err := subject.Validate(f.kinds); err != nil {
		return domain.Subject{}, err
	}
	if err := subject.Normalize(f.kinds); err != nil {
		return domain.Subject{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.subjects[archive][id] = subject
	return subject, nil
}

func (f *fakeStore) DeleteSubject(ctx context.Context, archive domain.ArchiveID, id domain.SubjectID, ifVersion *int64) error {
	subject, err := f.GetSubject(ctx, archive, id)
	if err != nil {
		return err
	}
	if ifVersion != nil && *ifVersion != subject.Version {
		return store.ErrVersionConflict
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	// Names anchored here move before the edges go, as in the real store.
	target, ok := domain.ReanchorTarget(id, f.subjectIDsLocked(archive), f.relsLocked(archive))
	for nameID, name := range f.famNames[archive] {
		if name.AnchorSubjectID != id {
			continue
		}
		if !ok {
			delete(f.famNames[archive], nameID)
			continue
		}
		name.AnchorSubjectID = target
		f.famNames[archive][nameID] = name
	}

	delete(f.subjects[archive], id)
	for relID, rel := range f.rels[archive] {
		if rel.FromID == id || rel.ToID == id {
			delete(f.rels[archive], relID)
		}
	}
	return nil
}

func (f *fakeStore) PutRelationship(ctx context.Context, rel *domain.Relationship) error {
	from, err := f.GetSubject(ctx, rel.ArchiveID, rel.FromID)
	if err != nil {
		return err
	}
	to, err := f.GetSubject(ctx, rel.ArchiveID, rel.ToID)
	if err != nil {
		return err
	}
	if err := domain.ValidateRelationship(rel, &from, &to); err != nil {
		return err
	}

	if rel.Type == domain.RelParent {
		graph, err := f.LoadGraph(ctx, rel.ArchiveID)
		if err != nil {
			return err
		}
		if graph.WouldCycle(rel.FromID, rel.ToID) {
			return domain.ValidationErrors{{
				Field: "fromSubjectId", Code: "cycle",
				Message: "this would make someone their own ancestor",
			}}
		}
	}

	rel.ID = domain.RelIDFor(rel.FromID, rel.Type, rel.ToID)

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rels[rel.ArchiveID] == nil {
		f.rels[rel.ArchiveID] = map[domain.RelID]domain.Relationship{}
	}
	f.rels[rel.ArchiveID][rel.ID] = *rel
	return nil
}

func (f *fakeStore) DeleteRelationship(_ context.Context, archive domain.ArchiveID, id domain.RelID) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.rels[archive][id]; !ok {
		return store.ErrNotFound
	}
	delete(f.rels[archive], id)
	return nil
}

func (f *fakeStore) ListRelationships(_ context.Context, archive domain.ArchiveID) ([]domain.Relationship, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := []domain.Relationship{}
	for _, rel := range f.rels[archive] {
		out = append(out, rel)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *fakeStore) LoadGraph(ctx context.Context, archive domain.ArchiveID) (*domain.Graph, error) {
	subjects, err := f.ListSubjects(ctx, archive, "")
	if err != nil {
		return nil, err
	}
	relationships, err := f.ListRelationships(ctx, archive)
	if err != nil {
		return nil, err
	}

	subjectPtrs := make([]*domain.Subject, 0, len(subjects))
	for i := range subjects {
		subjectPtrs = append(subjectPtrs, &subjects[i])
	}
	relPtrs := make([]*domain.Relationship, 0, len(relationships))
	for i := range relationships {
		relPtrs = append(relPtrs, &relationships[i])
	}
	return domain.NewGraph(subjectPtrs, relPtrs), nil
}

// The event half. Deleting one unlinks it from items, as the real store does.

func (f *fakeStore) CreateEvent(_ context.Context, event *domain.Event) error {
	if err := event.Validate(); err != nil {
		return err
	}
	if err := event.Normalize(); err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	event.Version = 1
	if f.events[event.ArchiveID] == nil {
		f.events[event.ArchiveID] = map[domain.EventID]domain.Event{}
	}
	f.events[event.ArchiveID][event.ID] = *event
	return nil
}

func (f *fakeStore) GetEvent(_ context.Context, archive domain.ArchiveID, id domain.EventID) (domain.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	event, ok := f.events[archive][id]
	if !ok {
		return domain.Event{}, store.ErrNotFound
	}
	return event, nil
}

func (f *fakeStore) ListEvents(_ context.Context, archive domain.ArchiveID) ([]domain.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := []domain.Event{}
	for _, event := range f.events[archive] {
		out = append(out, event)
	}
	store.SortEvents(out)
	return out, nil
}

func (f *fakeStore) PatchEvent(ctx context.Context, archive domain.ArchiveID, id domain.EventID, patch domain.EventPatch, ifVersion *int64) (domain.Event, error) {
	event, err := f.GetEvent(ctx, archive, id)
	if err != nil {
		return domain.Event{}, err
	}
	if ifVersion != nil && *ifVersion != event.Version {
		return domain.Event{}, store.ErrVersionConflict
	}

	patch.Apply(&event)
	event.Version++
	if err := event.Validate(); err != nil {
		return domain.Event{}, err
	}
	if err := event.Normalize(); err != nil {
		return domain.Event{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.events[archive][id] = event
	return event, nil
}

func (f *fakeStore) DeleteEvent(ctx context.Context, archive domain.ArchiveID, id domain.EventID, ifVersion *int64) error {
	event, err := f.GetEvent(ctx, archive, id)
	if err != nil {
		return err
	}
	if ifVersion != nil && *ifVersion != event.Version {
		return store.ErrVersionConflict
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	for itemID, item := range f.items[archive] {
		kept := store.WithoutEvent(item.EventIDs, id)
		if len(kept) == len(item.EventIDs) {
			continue
		}
		item.EventIDs = kept
		item.PruneRegions()
		item.Version++
		_ = item.Normalize(f.types)
		f.items[archive][itemID] = item
	}
	delete(f.events[archive], id)
	return nil
}

// The family half. Components and re-anchoring come from the same domain
// functions the real store uses, so the fake cannot drift from its rules.

func (f *fakeStore) subjectIDsLocked(archive domain.ArchiveID) []domain.SubjectID {
	ids := make([]domain.SubjectID, 0, len(f.subjects[archive]))
	for id := range f.subjects[archive] {
		ids = append(ids, id)
	}
	return ids
}

func (f *fakeStore) relsLocked(archive domain.ArchiveID) []domain.Relationship {
	rels := make([]domain.Relationship, 0, len(f.rels[archive]))
	for _, rel := range f.rels[archive] {
		rels = append(rels, rel)
	}
	return rels
}

func (f *fakeStore) familiesLocked(archive domain.ArchiveID) []domain.Family {
	names := make([]domain.FamilyName, 0, len(f.famNames[archive]))
	for _, name := range f.famNames[archive] {
		names = append(names, name)
	}
	return domain.BuildFamilies(f.subjectIDsLocked(archive), f.relsLocked(archive), names)
}

func (f *fakeStore) ListFamilies(_ context.Context, archive domain.ArchiveID) ([]domain.Family, error) {
	if err := f.take(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.familiesLocked(archive), nil
}

func (f *fakeStore) SetFamilyName(_ context.Context, archive domain.ArchiveID, subject domain.SubjectID, name string) (domain.Family, error) {
	name, err := domain.NormalizeFamilyName(name)
	if err != nil {
		return domain.Family{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	family, ok := domain.FamilyOf(f.familiesLocked(archive), subject)
	if !ok {
		return domain.Family{}, store.ErrNotFound
	}

	f.ticks++
	now := time.Date(2026, 1, 1, 0, 0, f.ticks, 0, time.UTC)
	var primary domain.FamilyName
	if family.Name != nil {
		primary = *family.Name
		primary.Name, primary.UpdatedAt = name, now
	} else {
		primary = domain.FamilyName{
			ID: domain.NewFamilyNameID(), ArchiveID: archive, AnchorSubjectID: subject,
			Name: name, CreatedAt: now, UpdatedAt: now,
		}
	}

	if f.famNames[archive] == nil {
		f.famNames[archive] = map[domain.FamilyNameID]domain.FamilyName{}
	}
	f.famNames[archive][primary.ID] = primary
	for _, other := range family.OtherNames {
		delete(f.famNames[archive], other.ID)
	}

	family.Name, family.OtherNames, family.ID = &primary, nil, primary.AnchorSubjectID
	return family, nil
}

func (f *fakeStore) DeleteFamilyName(_ context.Context, archive domain.ArchiveID, subject domain.SubjectID) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	family, ok := domain.FamilyOf(f.familiesLocked(archive), subject)
	if !ok {
		return store.ErrNotFound
	}
	for _, name := range family.Names() {
		delete(f.famNames[archive], name.ID)
	}
	return nil
}
