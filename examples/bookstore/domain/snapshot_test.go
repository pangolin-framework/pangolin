package domain

import "testing"

func TestBookSnapshot(t *testing.T) {
	b := Book{ID: "id", Title: "before", Version: 7}
	snapshot, e := b.Snapshot("tenant", "org.organization", "owner", "actor", "active")
	if e != nil {
		t.Fatal(e)
	}
	b.Title = "after"
	matches := func(s BookSnapshot) bool {
		x, e := s.Book()
		tenant, kind, owner := s.Owner()
		return e == nil && x.ID == "id" && x.Title == "before" && x.Version == 7 && tenant == "tenant" && kind == "org.organization" && owner == "owner" && s.Actor() == "actor" && s.State() == "active"
	}
	if !matches(snapshot) {
		t.Fatal("snapshot changed")
	}
	for _, mutate := range []func(*BookSnapshot){
		func(s *BookSnapshot) { s.title = "other" }, func(s *BookSnapshot) { s.id = "id2" }, func(s *BookSnapshot) { s.version++ },
		func(s *BookSnapshot) { s.tenant = "other" }, func(s *BookSnapshot) { s.kind = "other" }, func(s *BookSnapshot) { s.owner = "other" },
		func(s *BookSnapshot) { s.actor = "other" }, func(s *BookSnapshot) { s.state = "inactive" },
	} {
		v := snapshot
		mutate(&v)
		if v.Validate() != nil || matches(v) {
			t.Fatal("wrong projection escaped")
		}
	}
}
