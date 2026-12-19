package httpapi

import (
	"fmt"
	"net/http"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/httpapi/gen"
)

// listFamilies returns every connected component of the subject graph,
// one-member families included.
func (s *Server) listFamilies(w http.ResponseWriter, r *http.Request) error {
	member, _ := memberFrom(r.Context())

	for name := range r.URL.Query() {
		return errBadRequest(fmt.Sprintf("unknown query parameter %q", name))
	}

	families, err := s.Store.ListFamilies(r.Context(), member.ArchiveID)
	if err != nil {
		return err
	}
	out := make([]gen.Family, 0, len(families))
	for i := range families {
		out = append(out, toGenFamily(&families[i]))
	}
	return writeJSON(w, http.StatusOK, struct {
		Data []gen.Family `json:"data"`
	}{Data: out})
}

// putFamilyName names the family containing the subject in the path.
func (s *Server) putFamilyName(w http.ResponseWriter, r *http.Request) error {
	member, _ := memberFrom(r.Context())

	var body gen.FamilyNameSet
	if err := readJSON(r, &body); err != nil {
		return err
	}

	family, err := s.Store.SetFamilyName(r.Context(), member.ArchiveID, domain.SubjectID(r.PathValue("subjectId")), body.Name)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, toGenFamily(&family))
}

// deleteFamilyName unnames the family containing the subject in the path.
func (s *Server) deleteFamilyName(w http.ResponseWriter, r *http.Request) error {
	member, _ := memberFrom(r.Context())

	if err := s.Store.DeleteFamilyName(r.Context(), member.ArchiveID, domain.SubjectID(r.PathValue("subjectId"))); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func toGenFamily(f *domain.Family) gen.Family {
	out := gen.Family{
		Id:        string(f.ID),
		MemberIds: make([]string, len(f.MemberIDs)),
	}
	for i, id := range f.MemberIDs {
		out.MemberIds[i] = string(id)
	}
	if f.Name != nil {
		name, id := f.Name.Name, string(f.Name.ID)
		out.Name, out.NameId = &name, &id
	}
	if len(f.OtherNames) > 0 {
		others := make([]gen.FamilyNameRef, len(f.OtherNames))
		for i, n := range f.OtherNames {
			others[i] = gen.FamilyNameRef{Id: string(n.ID), Name: n.Name}
		}
		out.OtherNames = &others
	}
	return out
}
