package domain

import (
	"fmt"
	"math"
	"strings"
)

// Region is a spot tag: a dot, or a box, on one image file of an item,
// pointing at who or what is there.
//
// A region is extra detail on an item-level tag, never a replacement for one.
// Tagging Grandma at a spot also puts her in Subjects, so every filter, facet
// and index that reads item-level tags keeps working without knowing regions
// exist. Locations are the one exception: they have no item-level twin.
//
// Regions live on Item, not ItemCard. The card is what the spine index
// projects (see internal/store/card.go), and nothing that reads the index
// needs to know where on a picture someone is standing.
type Region struct {
	// ID is assigned by the server when a client leaves it out.
	ID RegionID `json:"id" dynamodbav:"id"`

	// FileID names the image: one version of a photo, one side of a
	// postcard, one page of a scrapbook. A region belongs to exactly one
	// file, because versions may be cropped differently.
	FileID FileID `json:"fileId" dynamodbav:"fileId"`

	// X and Y are the centre, normalized to 0..1 in the image's DISPLAYED
	// frame - after EXIF orientation is applied, which is the frame the
	// derivatives are rendered in and the frame a browser shows the
	// original in.
	X float64 `json:"x" dynamodbav:"x"`
	Y float64 `json:"y" dynamodbav:"y"`

	// W and H are optional. Zero is a dot; both positive is a box, still
	// centred on X,Y.
	W float64 `json:"w,omitempty" dynamodbav:"w,omitempty"`
	H float64 `json:"h,omitempty" dynamodbav:"h,omitempty"`

	Target RegionTarget `json:"target" dynamodbav:"target"`
}

// RegionTarget says what a region points at. Exactly the field matching Kind
// is set.
type RegionTarget struct {
	Kind      RegionKind `json:"kind" dynamodbav:"kind"`
	SubjectID SubjectID  `json:"subjectId,omitempty" dynamodbav:"subjectId,omitempty"`
	Tag       string     `json:"tag,omitempty" dynamodbav:"tag,omitempty"`
	EventID   EventID    `json:"eventId,omitempty" dynamodbav:"eventId,omitempty"`

	// Location is a label and an optional point, not a link to a Places
	// entity - there is none yet. Which is also why it is the one target
	// with no item-level twin.
	Location *Location `json:"location,omitempty" dynamodbav:"location,omitempty"`
}

// RegionKind is what a region points at. These values are the wire contract
// with archives-ui.
type RegionKind string

const (
	RegionSubject  RegionKind = "subject"
	RegionTag      RegionKind = "tag"
	RegionEvent    RegionKind = "event"
	RegionLocation RegionKind = "location"
)

// MaxRegions caps spot tags per item. Two hundred is far more than any real
// photograph needs, and keeps an item well clear of DynamoDB's 400 KB limit.
const MaxRegions = 200

// IsBox reports whether this region is a box rather than a dot.
func (r *Region) IsBox() bool { return r.W != 0 || r.H != 0 }

// regionContext is what a region is checked against: the item it lives on.
type regionContext struct {
	images   map[FileID]bool // files that exist AND are images
	files    map[FileID]bool // files that exist at all
	subjects map[SubjectID]bool
	tags     map[string]bool
	events   map[EventID]bool
}

func newRegionContext(i *Item) regionContext {
	ctx := regionContext{
		images:   make(map[FileID]bool, len(i.Files)),
		files:    make(map[FileID]bool, len(i.Files)),
		subjects: make(map[SubjectID]bool, len(i.Subjects)),
		tags:     make(map[string]bool, len(i.Tags)),
		events:   make(map[EventID]bool, len(i.EventIDs)),
	}
	for _, f := range i.Files {
		ctx.files[f.ID] = true
		if isImageContentType(f.ContentType) {
			ctx.images[f.ID] = true
		}
	}
	for _, s := range i.Subjects {
		ctx.subjects[s.ID] = true
	}
	for _, t := range i.Tags {
		ctx.tags[t] = true
	}
	for _, e := range i.EventIDs {
		ctx.events[e] = true
	}
	return ctx
}

func isImageContentType(ct string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "image/")
}

// targetPresent reports whether a region's target still has its item-level
// twin. Locations have none, so they are always present.
func (c regionContext) targetPresent(t RegionTarget) bool {
	switch t.Kind {
	case RegionSubject:
		return c.subjects[t.SubjectID]
	case RegionTag:
		return c.tags[t.Tag]
	case RegionEvent:
		return c.events[t.EventID]
	case RegionLocation:
		return true
	default:
		return false
	}
}

// PruneRegions drops every region whose file or target is gone.
//
// This is what keeps a spot from outliving its item-level tag. Removing a
// person chip in an edit form PATCHes `subjects` without mentioning regions,
// and their spot should go with them; deleting a file or an event should take
// its spots too. A client that sends `regions` explicitly is validated
// instead, because a dangling target there is a client bug worth a 400.
func (i *Item) PruneRegions() {
	if len(i.Regions) == 0 {
		return
	}
	ctx := newRegionContext(i)
	kept := i.Regions[:0:0]
	for _, r := range i.Regions {
		if ctx.images[r.FileID] && ctx.targetPresent(r.Target) {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		kept = nil
	}
	i.Regions = kept
}

// normalizeRegions assigns missing ids and fills in derived location fields.
func (i *Item) normalizeRegions() {
	if len(i.Regions) == 0 {
		i.Regions = nil
		return
	}
	for idx := range i.Regions {
		r := &i.Regions[idx]
		if r.ID == "" {
			r.ID = NewRegionID()
		}
		r.Target.Location.Normalize()
	}
}

// boxSlack absorbs float rounding at the edges: a box a client computed to
// sit exactly against the right edge can come out at 1.0000000000000002.
const boxSlack = 1e-9

func inUnit(v float64) bool { return v >= 0 && v <= 1 && !math.IsNaN(v) }

// validateRegions checks every spot tag against the item it is on.
func validateRegions(i *Item) ValidationErrors {
	if len(i.Regions) == 0 {
		return nil
	}

	var errs ValidationErrors
	if len(i.Regions) > MaxRegions {
		errs = append(errs, FieldError{
			Field: "regions", Code: "too_many",
			Message: fmt.Sprintf("an item holds at most %d spot tags, got %d", MaxRegions, len(i.Regions)),
		})
	}

	ctx := newRegionContext(i)
	seen := map[RegionID]bool{}

	for idx, r := range i.Regions {
		field := fmt.Sprintf("regions[%d]", idx)
		add := func(sub, code, msg string) {
			errs = append(errs, FieldError{Field: field + sub, Code: code, Message: msg})
		}

		if r.ID != "" {
			if seen[r.ID] {
				add(".id", "duplicate", fmt.Sprintf("region %q appears twice", r.ID))
			}
			seen[r.ID] = true
		}

		switch {
		case r.FileID == "":
			add(".fileId", "required", "a spot tag needs the file it is on")
		case !ctx.files[r.FileID]:
			add(".fileId", "unknown_file", fmt.Sprintf("file %q is not on this item", r.FileID))
		case !ctx.images[r.FileID]:
			add(".fileId", "not_an_image", fmt.Sprintf("file %q is not an image", r.FileID))
		}

		if !inUnit(r.X) {
			add(".x", "out_of_range", "x must be between 0 and 1")
		}
		if !inUnit(r.Y) {
			add(".y", "out_of_range", "y must be between 0 and 1")
		}
		if r.IsBox() {
			switch {
			case !(r.W > 0 && r.W <= 1):
				add(".w", "out_of_range", "a box needs a width greater than 0 and at most 1")
			case !(r.H > 0 && r.H <= 1):
				add(".h", "out_of_range", "a box needs a height greater than 0 and at most 1")
			case inUnit(r.X) && inUnit(r.Y) &&
				(r.X-r.W/2 < -boxSlack || r.X+r.W/2 > 1+boxSlack ||
					r.Y-r.H/2 < -boxSlack || r.Y+r.H/2 > 1+boxSlack):
				add("", "out_of_bounds", "the box must stay inside the image")
			}
		}

		errs = append(errs, validateRegionTarget(field+".target", r.Target, ctx)...)
	}
	return errs
}

func validateRegionTarget(field string, t RegionTarget, ctx regionContext) ValidationErrors {
	var errs ValidationErrors
	add := func(sub, code, msg string) {
		errs = append(errs, FieldError{Field: field + sub, Code: code, Message: msg})
	}

	// Exactly the field matching the kind is set. A target carrying two is
	// ambiguous, and quietly picking one would store something the client
	// did not mean.
	set := map[RegionKind]bool{
		RegionSubject:  t.SubjectID != "",
		RegionTag:      t.Tag != "",
		RegionEvent:    t.EventID != "",
		RegionLocation: t.Location != nil,
	}
	names := map[RegionKind]string{
		RegionSubject: ".subjectId", RegionTag: ".tag", RegionEvent: ".eventId", RegionLocation: ".location",
	}

	if _, known := set[t.Kind]; !known {
		add(".kind", "invalid", fmt.Sprintf("%q is not a spot tag kind; expected subject, tag, event or location", t.Kind))
		return errs
	}
	for _, kind := range []RegionKind{RegionSubject, RegionTag, RegionEvent, RegionLocation} {
		if kind != t.Kind && set[kind] {
			add(names[kind], "unexpected", fmt.Sprintf("a %s spot tag cannot also carry %s", t.Kind, strings.TrimPrefix(names[kind], ".")))
		}
	}

	switch t.Kind {
	case RegionSubject:
		switch {
		case t.SubjectID == "":
			add(".subjectId", "required", "a subject spot tag needs subjectId")
		case !ctx.subjects[t.SubjectID]:
			add(".subjectId", "not_on_item", fmt.Sprintf("subject %q must also be in the item's subjects", t.SubjectID))
		}
	case RegionTag:
		switch {
		case t.Tag == "":
			add(".tag", "required", "a tag spot tag needs tag")
		case !ctx.tags[t.Tag]:
			add(".tag", "not_on_item", fmt.Sprintf("tag %q must also be in the item's tags", t.Tag))
		}
	case RegionEvent:
		switch {
		case t.EventID == "":
			add(".eventId", "required", "an event spot tag needs eventId")
		case !ctx.events[t.EventID]:
			add(".eventId", "not_on_item", fmt.Sprintf("event %q must also be in the item's eventIds", t.EventID))
		}
	case RegionLocation:
		if t.Location == nil {
			add(".location", "required", "a location spot tag needs location")
		} else if err := t.Location.Validate(); err != nil {
			add(".location", "invalid", err.Error())
		}
	}
	return errs
}
