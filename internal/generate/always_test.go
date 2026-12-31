package generate_test

import (
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

type namedAdapter struct {
	name   string
	claims string
	advice string
}

func (a namedAdapter) Name() string { return a.name }

func (a namedAdapter) Outputs(config.Config, string) ([]generate.Output, error) { return nil, nil }

func (a namedAdapter) Claims(item generate.Item) bool { return item.Path == a.claims }

// advisingAdapter also says what to do about a conflict on its path.
type advisingAdapter struct{ namedAdapter }

func (a advisingAdapter) Advice(path string) string {
	if path != a.claims {
		return ""
	}
	return a.advice
}

func names(adapters []generate.Adapter) []string {
	list := []string{}
	for _, a := range adapters {
		list = append(list, a.Name())
	}
	return list
}

func TestRegisterAlways(t *testing.T) {
	if got := generate.Always(); len(got) != 0 {
		t.Fatalf("Always() = %v before any registration, want none", names(got))
	}
	t.Cleanup(generate.Register(namedAdapter{name: "harness", claims: "harness.md"}))
	removeB := generate.RegisterAlways(namedAdapter{name: "b", claims: "b.md"})
	removeA := generate.RegisterAlways(namedAdapter{name: "a", claims: "a.md"})

	got := names(generate.Always())

	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("Always() = %v; want the always-on adapters by name: [a b]", got)
	}
	// An always-on adapter is not found by a harness id that happens to match.
	if _, ok := generate.Lookup("a"); ok {
		t.Error(`Lookup("a") found the always-on adapter; want only harness adapters`)
	}
	if _, ok := generate.Lookup("harness"); !ok {
		t.Error(`Lookup("harness") did not find the harness adapter`)
	}
	for _, path := range []string{"a.md", "b.md", "harness.md"} {
		if !generate.Claimed(generate.Item{Path: path, Kind: generate.KindFile}) {
			t.Errorf("Claimed(%q) = false, want true", path)
		}
	}

	removeA()
	removeB()

	if got := generate.Always(); len(got) != 0 {
		t.Errorf("Always() = %v after both were removed, want none", names(got))
	}
	if generate.Claimed(generate.Item{Path: "a.md", Kind: generate.KindFile}) {
		t.Error(`Claimed("a.md") = true after its adapter was removed`)
	}
}

func TestAdvice(t *testing.T) {
	t.Cleanup(generate.Register(namedAdapter{name: "silent", claims: "silent.md"}))
	t.Cleanup(generate.Register(advisingAdapter{namedAdapter{name: "harness", claims: "harness.md", advice: "ask the harness"}}))
	t.Cleanup(generate.RegisterAlways(advisingAdapter{namedAdapter{name: "always", claims: "always.md", advice: "ask the always-on adapter"}}))

	tests := []struct {
		path string
		want string
	}{
		{path: "harness.md", want: "ask the harness"},
		{path: "always.md", want: "ask the always-on adapter"},
		{path: "silent.md", want: ""},
		{path: "unknown.md", want: ""},
	}
	for _, tt := range tests {
		if got := generate.Advice(tt.path); got != tt.want {
			t.Errorf("Advice(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}
