package httpapi

import (
	"time"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/domain/itemtypes"
	"github.com/jfortner8/archive-api/internal/domain/subjecttypes"
	"github.com/jfortner8/archive-api/internal/httpapi/gen"
)

func ptr[T any](v T) *T { return &v }

// optional returns nil for a zero value, so an absent string does not
// serialize as "".
func optional[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

// fileURLs is what a handler resolves before converting an item: a presigned
// download URL per file, plus how long they last.
//
// They are resolved in bulk and returned inline rather than fetched one
// request at a time. Presigning is local HMAC arithmetic, not a network call,
// so doing sixty of them costs microseconds - whereas asking the client to
// fetch sixty URLs cost it sixty round trips before anything rendered.
type fileURLs struct {
	byFile map[domain.FileID]string

	// byVariant is keyed by file id then rung, so a response can hand the
	// client every size it might want in one go rather than making it ask.
	byVariant map[domain.FileID]map[string]string

	expiresIn int
}

func toGenItem(item domain.Item, urls fileURLs) gen.Item {
	card := toGenCard(item.ItemCard, urls)

	files := make([]gen.File, 0, len(item.Files))
	for _, f := range item.Files {
		files = append(files, toGenFile(f, urls))
	}

	out := gen.Item{
		Id:             card.Id,
		ArchiveId:      card.ArchiveId,
		TypeId:         card.TypeId,
		TypeVersion:    card.TypeVersion,
		Title:          card.Title,
		Date:           card.Date,
		DateNormalized: card.DateNormalized,
		Location:       card.Location,
		PlaceId:        card.PlaceId,
		Tags:           card.Tags,
		Subjects:       card.Subjects,
		Credits:        card.Credits,
		Custody:        card.Custody,
		EventIds:       card.EventIds,
		Capabilities:   card.Capabilities,
		CoverFileId:    card.CoverFileId,
		CoverPinned:    card.CoverPinned,
		NeedsReview:    card.NeedsReview,
		CoverUrl:       card.CoverUrl,
		CoverWidth:     card.CoverWidth,
		CoverHeight:    card.CoverHeight,
		FileCount:      card.FileCount,
		VariantLabels:  card.VariantLabels,
		CreatedAt:      card.CreatedAt,
		UpdatedAt:      card.UpdatedAt,
		Notes:          optional(item.Notes),
		Files:          files,
	}
	if len(item.Attributes) > 0 {
		out.Attributes = &item.Attributes
	}
	if len(item.Regions) > 0 {
		regions := toGenRegions(item.Regions)
		out.Regions = &regions
	}
	return out
}

func toGenRegions(regions []domain.Region) []gen.Region {
	out := make([]gen.Region, 0, len(regions))
	for _, r := range regions {
		region := gen.Region{
			Id:     optional(string(r.ID)),
			FileId: string(r.FileID),
			X:      r.X,
			Y:      r.Y,
			Target: gen.RegionTarget{
				Kind:      gen.RegionTargetKind(r.Target.Kind),
				SubjectId: optional(string(r.Target.SubjectID)),
				Tag:       optional(r.Target.Tag),
				EventId:   optional(string(r.Target.EventID)),
				Location:  toGenLocation(r.Target.Location),
			},
		}
		if r.IsBox() {
			region.W, region.H = ptr(r.W), ptr(r.H)
		}
		out = append(out, region)
	}
	return out
}

func fromGenRegions(regions []gen.Region) []domain.Region {
	out := make([]domain.Region, 0, len(regions))
	for _, r := range regions {
		region := domain.Region{
			FileID: domain.FileID(r.FileId),
			X:      r.X,
			Y:      r.Y,
			Target: domain.RegionTarget{
				Kind:     domain.RegionKind(r.Target.Kind),
				Location: fromGenLocation(r.Target.Location),
			},
		}
		if r.Id != nil {
			region.ID = domain.RegionID(*r.Id)
		}
		if r.W != nil {
			region.W = *r.W
		}
		if r.H != nil {
			region.H = *r.H
		}
		if r.Target.SubjectId != nil {
			region.Target.SubjectID = domain.SubjectID(*r.Target.SubjectId)
		}
		if r.Target.Tag != nil {
			region.Target.Tag = *r.Target.Tag
		}
		if r.Target.EventId != nil {
			region.Target.EventID = domain.EventID(*r.Target.EventId)
		}
		out = append(out, region)
	}
	return out
}

func toGenCard(card domain.ItemCard, urls fileURLs) gen.ItemCard {
	tags := card.Tags
	if tags == nil {
		tags = []string{}
	}

	subjects := make([]gen.SubjectRef, 0, len(card.Subjects))
	for _, s := range card.Subjects {
		subjects = append(subjects, gen.SubjectRef{
			Id: string(s.ID), Kind: s.Kind, Name: s.Name,
		})
	}

	capabilities := make([]gen.MediaFamily, 0, len(card.Capabilities))
	for _, c := range card.Capabilities {
		capabilities = append(capabilities, gen.MediaFamily(c))
	}

	out := gen.ItemCard{
		Id:             string(card.ID),
		ArchiveId:      string(card.ArchiveID),
		TypeId:         card.TypeID,
		TypeVersion:    card.TypeVersion,
		Title:          card.Title,
		Date:           toGenDate(card.Date),
		DateNormalized: toGenDateNormalized(card.DateNorm),
		Location:       toGenLocation(card.Location),
		PlaceId:        optional(string(card.PlaceID)),
		Tags:           tags,
		Subjects:       subjects,
		Credits:        toGenCredits(card.Credits),
		Custody:        toGenCustody(card.Custody),
		EventIds:       fromEventIDs(card.EventIDs),
		Capabilities:   capabilities,
		CoverFileId:    optional(string(card.CoverFileID)),
		CoverWidth:     optional(card.CoverWidth),
		CoverHeight:    optional(card.CoverHeight),
		FileCount:      card.FileCount,
		CreatedAt:      card.CreatedAt,
		UpdatedAt:      card.UpdatedAt,
	}
	if len(card.VariantLabels) > 0 {
		out.VariantLabels = ptr(card.VariantLabels)
	}
	if card.CoverPinned {
		out.CoverPinned = ptr(true)
	}
	if card.NeedsReview {
		out.NeedsReview = ptr(true)
	}
	if url, ok := urls.byFile[card.CoverFileID]; ok {
		out.CoverUrl = ptr(url)
	}
	return out
}

func toGenFile(f domain.File, urls fileURLs) gen.File {
	out := gen.File{
		Id:               string(f.ID),
		Role:             f.Role,
		ContentType:      f.ContentType,
		SizeBytes:        f.SizeBytes,
		OriginalFilename: optional(f.OriginalFilename),
		Label:            optional(f.Label),
		Width:            optional(f.Width),
		Height:           optional(f.Height),
		Status:           gen.FileStatus(f.Status),
	}
	if url, ok := urls.byFile[f.ID]; ok {
		out.Url = ptr(url)
		out.UrlExpiresIn = ptr(urls.expiresIn)
	}

	if len(f.Variants) > 0 {
		variants := make([]gen.FileVariant, 0, len(f.Variants))
		for _, v := range f.Variants {
			entry := gen.FileVariant{
				Name:      gen.FileVariantName(v.Name),
				Width:     v.Width,
				Height:    v.Height,
				SizeBytes: v.Bytes,
			}
			if url, ok := urls.byVariant[f.ID][v.Name]; ok {
				entry.Url = ptr(url)
			}
			variants = append(variants, entry)
		}
		out.Variants = ptr(variants)
	}
	return out
}

func toGenDate(d *domain.ArchiveDate) *gen.ArchiveDate {
	if d == nil {
		return nil
	}
	out := &gen.ArchiveDate{
		Kind:  gen.ArchiveDateKind(d.Kind),
		Date:  optional(d.Date),
		Start: optional(d.Start),
		End:   optional(d.End),
	}
	if d.Unit != "" {
		out.Unit = ptr(gen.ArchiveDateUnit(d.Unit))
	}
	return out
}

func fromGenDate(d *gen.ArchiveDate) *domain.ArchiveDate {
	if d == nil {
		return nil
	}
	out := &domain.ArchiveDate{Kind: domain.DateKind(d.Kind)}
	if d.Date != nil {
		out.Date = *d.Date
	}
	if d.Start != nil {
		out.Start = *d.Start
	}
	if d.End != nil {
		out.End = *d.End
	}
	if d.Unit != nil {
		out.Unit = domain.CircaUnit(*d.Unit)
	}
	return out
}

// toGenDateNormalized parses the stored instants back into times. A value
// that cannot be parsed is dropped rather than returned as a zero time,
// which would read as the year 1.
func toGenDateNormalized(n *domain.Normalized) *gen.DateNormalized {
	if n == nil {
		return nil
	}

	sort, err1 := time.Parse(time.RFC3339Nano, n.Sort)
	earliest, err2 := time.Parse(time.RFC3339Nano, n.Earliest)
	latest, err3 := time.Parse(time.RFC3339Nano, n.Latest)
	if err1 != nil || err2 != nil || err3 != nil {
		return nil
	}

	return &gen.DateNormalized{
		DateSort:      sort,
		DateEarliest:  earliest,
		DateLatest:    latest,
		DatePrecision: gen.DateNormalizedDatePrecision(n.Precision),
		DateBandTier:  gen.DateNormalizedDateBandTier(n.BandTier),
	}
}

func toGenLocation(l *domain.Location) *gen.ArchiveLocation {
	if l == nil {
		return nil
	}
	out := &gen.ArchiveLocation{
		Label:        l.Label,
		Lat:          l.Lat,
		Lon:          l.Lon,
		RadiusMeters: optional(l.RadiusMeters),
	}
	if l.Confidence != "" {
		out.Confidence = ptr(gen.ArchiveLocationConfidence(l.Confidence))
	}
	return out
}

func fromGenLocation(l *gen.ArchiveLocation) *domain.Location {
	if l == nil {
		return nil
	}
	out := &domain.Location{Label: l.Label, Lat: l.Lat, Lon: l.Lon}
	if l.Confidence != nil {
		out.Confidence = domain.ConfidenceRadius(*l.Confidence)
	}
	return out
}

func fromGenCredits(credits *[]gen.Credit) []domain.Credit {
	if credits == nil {
		return nil
	}
	out := make([]domain.Credit, 0, len(*credits))
	for _, c := range *credits {
		credit := domain.Credit{Role: domain.CreditRole(c.Role), Name: c.Name}
		if c.SubjectId != nil {
			credit.SubjectID = domain.SubjectID(*c.SubjectId)
		}
		out = append(out, credit)
	}
	return out
}

// fromGenCustody returns nil for a custody with nothing in it, so an empty
// object clears rather than storing an empty shell.
func fromGenCustody(c *gen.Custody) *domain.Custody {
	if c == nil {
		return nil
	}
	out := &domain.Custody{Location: fromGenLocation(c.Location)}
	if out.Location != nil && out.Location.Label == "" {
		out.Location = nil
	}
	if c.HolderSubjectId != nil {
		out.HolderSubjectID = domain.SubjectID(*c.HolderSubjectId)
	}
	if c.HolderName != nil {
		out.HolderName = *c.HolderName
	}
	if c.Notes != nil {
		out.Notes = *c.Notes
	}
	if out.IsEmpty() {
		return nil
	}
	return out
}

func toGenCredits(credits []domain.Credit) *[]gen.Credit {
	if len(credits) == 0 {
		return nil
	}
	out := make([]gen.Credit, 0, len(credits))
	for _, c := range credits {
		out = append(out, gen.Credit{
			Role: gen.CreditRole(c.Role), Name: c.Name, SubjectId: optional(string(c.SubjectID)),
		})
	}
	return &out
}

func toGenCustody(c *domain.Custody) *gen.Custody {
	if c == nil {
		return nil
	}
	return &gen.Custody{
		HolderSubjectId: optional(string(c.HolderSubjectID)),
		HolderName:      optional(c.HolderName),
		Location:        toGenLocation(c.Location),
		Notes:           optional(c.Notes),
	}
}

func fromGenSubjects(refs *[]gen.SubjectRef) []domain.SubjectRef {
	if refs == nil {
		return nil
	}
	out := make([]domain.SubjectRef, 0, len(*refs))
	for _, s := range *refs {
		out = append(out, domain.SubjectRef{
			ID: domain.SubjectID(s.Id), Kind: s.Kind, Name: s.Name,
		})
	}
	return out
}

func toGenArchive(a domain.Archive) gen.Archive {
	return gen.Archive{
		Id:        string(a.ID),
		Name:      a.Name,
		CreatedBy: string(a.CreatedBy),
		CreatedAt: a.CreatedAt,
		UpdatedAt: a.UpdatedAt,
	}
}

func toGenMember(m domain.Member) gen.Member {
	return gen.Member{
		AccountId:   string(m.AccountID),
		DisplayName: optional(m.DisplayName),
		Role:        gen.Role(m.Role),
		JoinedAt:    m.JoinedAt,
	}
}

func toGenItemType(t *itemtypes.Type) gen.ItemType {
	slots := make([]gen.ItemTypeSlot, 0, len(t.Slots))
	for _, slot := range t.Slots {
		accepts := make([]gen.MediaFamily, 0, len(slot.Accepts))
		for _, a := range slot.Accepts {
			accepts = append(accepts, gen.MediaFamily(a))
		}

		out := gen.ItemTypeSlot{
			Id:      slot.ID,
			Label:   slot.Label,
			Accepts: accepts,
			Min:     slot.Min,
			Max:     slot.Max,
			Ordered: slot.Ordered,
		}
		if slot.MaxSizeBytes > 0 {
			out.MaxSizeBytes = ptr(slot.MaxSizeBytes)
		}
		if slot.Deprecated {
			out.Deprecated = ptr(true)
		}
		if len(slot.RenamedFrom) > 0 {
			out.RenamedFrom = ptr(slot.RenamedFrom)
		}
		slots = append(slots, out)
	}

	presentation := make([]gen.ItemTypePresentation, 0, len(t.Presentation))
	for _, p := range t.Presentation {
		presentation = append(presentation, gen.ItemTypePresentation{
			Primitive: gen.ItemTypePresentationPrimitive(p.Primitive),
			Slots:     p.Slots,
		})
	}

	out := gen.ItemType{
		Id:           t.ID,
		Label:        t.Label,
		Version:      t.Version,
		Icon:         optional(t.Icon),
		Category:     optional(t.Category),
		Slots:        slots,
		Presentation: presentation,
	}
	out.Cover.Prefer = t.Cover.Prefer
	if t.Deprecated {
		out.Deprecated = ptr(true)
	}
	if len(t.CreditRoles) > 0 {
		roles := make([]gen.ItemTypeCreditRoles, 0, len(t.CreditRoles))
		for _, r := range t.CreditRoles {
			roles = append(roles, gen.ItemTypeCreditRoles(r))
		}
		out.CreditRoles = &roles
	}

	if len(t.Attributes) > 0 {
		attrs := make([]gen.ItemTypeAttribute, 0, len(t.Attributes))
		for _, a := range t.Attributes {
			attr := gen.ItemTypeAttribute{
				Id:    a.ID,
				Label: a.Label,
				Type:  gen.ItemTypeAttributeType(a.Kind),
				Min:   a.Min,
				Max:   a.Max,
			}
			if len(a.Options) > 0 {
				attr.Options = ptr(a.Options)
			}
			attrs = append(attrs, attr)
		}
		out.Attributes = ptr(attrs)
	}

	return out
}

func toGenSubject(s *domain.Subject, urls map[domain.SubjectID]string) gen.Subject {
	aliases := s.Aliases
	if aliases == nil {
		aliases = []string{}
	}

	out := gen.Subject{
		Id:              string(s.ID),
		ArchiveId:       string(s.ArchiveID),
		Kind:            s.Kind,
		KindVersion:     s.KindVersion,
		DisplayName:     s.DisplayName,
		Nickname:        optional(s.Nickname),
		GivenNames:      optional(s.GivenNames),
		FamilyName:      optional(s.FamilyName),
		Aliases:         aliases,
		Birth:           toGenDate(s.Birth),
		BirthNormalized: toGenDateNormalized(s.BirthNorm),
		Death:           toGenDate(s.Death),
		DeathNormalized: toGenDateNormalized(s.DeathNorm),
		Notes:           optional(s.Notes),
		CoverItemId:     optional(string(s.CoverItemID)),
		CreatedAt:       s.CreatedAt,
		UpdatedAt:       s.UpdatedAt,
	}
	if len(s.Attributes) > 0 {
		out.Attributes = &s.Attributes
	}
	if url, ok := urls[s.ID]; ok {
		out.CoverUrl = ptr(url)
	}
	return out
}

func toGenRelationship(r *domain.Relationship) gen.Relationship {
	return gen.Relationship{
		Id:            string(r.ID),
		Type:          gen.RelationshipType(r.Type),
		FromSubjectId: string(r.FromID),
		ToSubjectId:   string(r.ToID),
		Start:         toGenDate(r.Start),
		End:           toGenDate(r.End),
		Notes:         optional(r.Notes),
		PartnerType:   optional(gen.PartnerType(r.PartnerType)),
		EndReason:     optional(gen.EndReason(r.EndReason)),
		EventId:       optional(string(r.EventID)),
	}
}

func toGenSubjectKind(k *subjecttypes.Kind) gen.SubjectKind {
	out := gen.SubjectKind{
		Id:      k.ID,
		Label:   k.Label,
		Plural:  k.Plural,
		Version: k.Version,
		Icon:    optional(k.Icon),
	}
	if len(k.Attributes) > 0 {
		attrs := make([]gen.ItemTypeAttribute, 0, len(k.Attributes))
		for _, a := range k.Attributes {
			attr := gen.ItemTypeAttribute{
				Id:    a.ID,
				Label: a.Label,
				Type:  gen.ItemTypeAttributeType(a.Kind),
				Min:   a.Min,
				Max:   a.Max,
			}
			if len(a.Options) > 0 {
				attr.Options = ptr(a.Options)
			}
			attrs = append(attrs, attr)
		}
		out.Attributes = ptr(attrs)
	}
	return out
}
