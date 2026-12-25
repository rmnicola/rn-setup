package steps

import (
	"reflect"
	"testing"
)

func TestAllCanonicalOrderAndMetadata(t *testing.T) {
	all := All()
	got := make([]string, len(all))
	for i, step := range all {
		got[i] = step.ID()
		if step.Title() == "" || step.Description() == "" {
			t.Errorf("step %s missing title/description", step.ID())
		}
	}
	want := []string{"tpm", "openrgb", "keyboard", "hardware", "cleanup", "links", "apps", "calendar", "bitwarden", "aircon"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("step order = %v, want %v", got, want)
	}
	byID := make(map[string]bool, len(all))
	for _, step := range all {
		byID[step.ID()] = step.Destructive()
	}
	if byID["tpm"] {
		t.Error("tpm must not be destructive")
	}
	if byID["openrgb"] {
		t.Error("openrgb must not be destructive")
	}
	if byID["keyboard"] {
		t.Error("keyboard must not be destructive")
	}
	if byID["links"] {
		t.Error("links must not be destructive")
	}
	if byID["apps"] {
		t.Error("apps must not be destructive")
	}
	if byID["calendar"] {
		t.Error("calendar must not be destructive")
	}
	if byID["bitwarden"] {
		t.Error("bitwarden must not be destructive")
	}
	if byID["aircon"] {
		t.Error("aircon must not be destructive")
	}
	if !byID["cleanup"] {
		t.Error("cleanup must remain destructive")
	}
}
