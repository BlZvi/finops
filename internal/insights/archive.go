package insights

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

// WriteSnapshot publishes only complete snapshots. A reader never sees an
// in-flight collection. A single history directory is one collection scope.
func WriteSnapshot(dir string, s fleet.Snapshot) (string, error) {
	if err := s.Prepare(nil); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".collect-*.tmp")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(s)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	name := filepath.Join(dir, "snapshot-"+s.AsOf.UTC().Format("20060102T150405.000000000Z")+".json")
	// Create a hard link instead of replacing an existing observation.
	if err := os.Link(f.Name(), name); err != nil {
		return "", err
	}
	return name, nil
}

// ArchiveFiles returns the newest observations in chronological order.
// Keep history on disk independently of the in-memory dashboard window.
func ArchiveFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasPrefix(e.Name(), "snapshot-") && strings.HasSuffix(e.Name(), ".json") {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	if len(paths) > 366 {
		paths = paths[len(paths)-366:]
	}
	return paths, nil
}

func ReadSnapshots(paths []string) ([]fleet.Snapshot, error) {
	list := make([]fleet.Snapshot, 0, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var s fleet.Snapshot
		if err := json.Unmarshal(data, &s); err != nil {
			return nil, fmt.Errorf("snapshot %s: %w", filepath.Base(path), err)
		}
		if err := s.Prepare(nil); err != nil {
			return nil, err
		}
		if len(list) > 0 && list[0].Demo != s.Demo {
			return nil, fmt.Errorf("keep demo and real snapshots in separate directories")
		}
		list = append(list, s)
	}
	slices.SortFunc(list, func(a, b fleet.Snapshot) int { return a.AsOf.Compare(b.AsOf) })
	for i := 1; i < len(list); i++ {
		if list[i].AsOf.Equal(list[i-1].AsOf) {
			return nil, fmt.Errorf("duplicate snapshot timestamp")
		}
	}
	return list, nil
}

type Observation struct {
	At       time.Time `json:"at"`
	Count    int       `json:"count"`
	Daily    float64   `json:"dailyUSD"`
	Unpriced int       `json:"unpriced"`
}

type Change struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Cloud         string    `json:"cloud"`
	Account       string    `json:"account"`
	Owner         string    `json:"owner"`
	Before        *float64  `json:"beforeUSD"`
	After         *float64  `json:"afterUSD"`
	Difference    *float64  `json:"differenceUSD"`
	Why           []string  `json:"why"`
	PreviousOwner string    `json:"previousOwner,omitempty"`
	Created       time.Time `json:"created"`
}

func Changes(prev, next []fleet.Row) []Change {
	out := []Change{}
	old := map[string]fleet.Row{}
	for _, r := range prev {
		old[r.ID] = r
	}
	add := func(a, b fleet.Row) {
		r := b
		var why []string
		switch {
		case a.ID == "":
			why = append(why, "First seen")
			a.Run = fleet.USD(0)
		case b.ID == "":
			r = a
			why = append(why, "No longer observed")
			b.Run = fleet.USD(0)
		default:
			if a.State != b.State {
				why = append(why, a.State+" → "+b.State)
			}
			if a.Class != b.Class {
				why = append(why, a.Class+" → "+b.Class)
			}
			if a.GiB != b.GiB {
				why = append(why, fmt.Sprintf("%.6g → %.6g GiB", a.GiB, b.GiB))
			}
			if a.Name != b.Name {
				why = append(why, "Renamed")
			}
			if !maps.Equal(a.Tags, b.Tags) || !maps.Equal(a.Sources, b.Sources) {
				why = append(why, "Tags changed")
			}
			if (a.Run == nil) != (b.Run == nil) {
				why = append(why, "Price coverage changed")
			}
			if a.Run != nil && b.Run != nil && *a.Run != *b.Run && a.State == b.State && a.Class == b.Class && a.GiB == b.GiB {
				why = append(why, "Rate changed")
			}
		}
		if len(why) == 0 {
			return
		}
		c := Change{ID: r.ID, Name: r.Name, Account: r.Account, Cloud: r.Cloud, Owner: r.Tags["owner"], Before: a.Run, After: b.Run, Why: why, Created: r.Created}
		if a.Tags["owner"] != r.Tags["owner"] {
			c.PreviousOwner = a.Tags["owner"]
		}
		if a.Run != nil && b.Run != nil {
			c.Difference = fleet.USD(*b.Run - *a.Run)
		}
		out = append(out, c)
	}
	for _, r := range next {
		add(old[r.ID], r)
		delete(old, r.ID)
	}
	for _, r := range old {
		add(r, fleet.Row{})
	}
	abs := func(x *float64) float64 {
		if x == nil {
			return -1
		}
		return math.Abs(*x)
	}
	slices.SortFunc(out, func(a, b Change) int {
		if abs(a.Difference) > abs(b.Difference) {
			return -1
		}
		if abs(a.Difference) < abs(b.Difference) {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}
