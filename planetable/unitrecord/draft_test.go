package unitrecord_test

import (
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/unitrecord"
)

func TestDraftIsAPayloadThePlaneParses(t *testing.T) {
	h1, h2 := strings.Repeat("a", 64), strings.Repeat("b", 64)
	draft, err := unitrecord.Draft("desk-1", 1, "k", []string{h1, h2}, []byte(good))
	if err != nil {
		t.Fatal(err)
	}
	p, err := plane.ParseUnitRecordPayload(draft)
	if err != nil {
		t.Fatalf("the plane refuses the draft: %v", err)
	}
	if p.Unit != "desk-1" || p.Version != 1 || p.OwnerKeyID != "k" || strings.Join(p.Specs, ",") != h1+","+h2 {
		t.Fatalf("drafted as %+v", p)
	}
	if _, err := unitrecord.StatementOf(p); err != nil {
		t.Fatalf("the drafted statement: %v", err)
	}
	again, err := unitrecord.Draft("desk-1", 1, "k", []string{h1, h2}, []byte(good))
	if err != nil || string(again) != string(draft) {
		t.Fatalf("the same input drafted other bytes (%v)", err)
	}
}

func TestDraftRefuses(t *testing.T) {
	h := strings.Repeat("a", 64)
	for name, draft := range map[string]func() ([]byte, error){
		"a bad unit name":        func() ([]byte, error) { return unitrecord.Draft("Desk", 1, "k", []string{h}, []byte(good)) },
		"version 0":              func() ([]byte, error) { return unitrecord.Draft("desk-1", 0, "k", []string{h}, []byte(good)) },
		"no owner":               func() ([]byte, error) { return unitrecord.Draft("desk-1", 1, "", []string{h}, []byte(good)) },
		"no specs":               func() ([]byte, error) { return unitrecord.Draft("desk-1", 1, "k", nil, []byte(good)) },
		"a spec twice":           func() ([]byte, error) { return unitrecord.Draft("desk-1", 1, "k", []string{h, h}, []byte(good)) },
		"an empty statement":     func() ([]byte, error) { return unitrecord.Draft("desk-1", 1, "k", []string{h}, []byte(`{}`)) },
		"two statements":         func() ([]byte, error) { return unitrecord.Draft("desk-1", 1, "k", []string{h}, []byte(good+good)) },
		"version 2, none before": func() ([]byte, error) { return unitrecord.Draft("desk-1", 2, "k", []string{h}, []byte(good)) },
	} {
		if raw, err := draft(); err == nil {
			t.Errorf("%s: drafted %s", name, raw)
		}
	}
}
