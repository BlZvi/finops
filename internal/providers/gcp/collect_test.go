package gcp

import (
	"slices"
	"testing"
)

func TestLabelsMatchConfiguredKeysInAnyCase(t *testing.T) {
	keys := []string{"Team", "Owner", "owner", "env"}
	if got := labelKeys(keys); !slices.Equal(got, []string{"Team", "Owner", "owner", "env", "team"}) {
		t.Fatal(got)
	}
	for label, want := range map[string]string{"team": "Team", "owner": "owner", "env": "env"} {
		if got := tagKey(keys, label); got != want {
			t.Errorf("%s: got %s, want %s", label, got, want)
		}
	}
}
