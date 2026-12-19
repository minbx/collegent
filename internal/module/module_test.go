package module

import (
	"errors"
	"strings"
	"testing"
)

type named string

func (n named) ID() string { return string(n) }

type needs struct {
	named
	what []string
}

func (n needs) Requires() []string { return n.what }

func TestRegistryChecksIDsAndRequirements(t *testing.T) {
	if _, err := NewRegistry(named("vault"), named("vault")); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a module registered twice: %v", err)
	}
	if _, err := NewRegistry(named("")); err == nil {
		t.Error("a module without an ID was accepted")
	}
	if _, err := NewRegistry(needs{named("lesson"), []string{"kb"}}); err == nil || !strings.Contains(err.Error(), `needs module "kb"`) {
		t.Errorf("a missing requirement: %v", err)
	}
	r, err := NewRegistry(needs{named("lesson"), []string{"kb"}}, named("kb"))
	if err != nil {
		t.Fatal(err)
	}
	if got := Each[Requirer](r); len(got) != 1 {
		t.Errorf("Each found %d requirers", len(got))
	}
	if m, ok := r.Get("kb"); !ok || m.ID() != "kb" {
		t.Error("Get")
	}
	var none *Registry
	if none.All() != nil || len(Each[Module](none)) != 0 {
		t.Error("a nil registry has modules")
	}
}

func TestDeclined(t *testing.T) {
	if msg, err := Declined(NotApproved{"用户没有同意"}); err != nil || msg != "用户没有同意" {
		t.Errorf("a refusal is an answer: %q %v", msg, err)
	}
	if _, err := Declined(errBoom); err != errBoom {
		t.Error("other errors pass on")
	}
}

var errBoom = errors.New("boom")
