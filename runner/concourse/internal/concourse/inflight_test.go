package concourse

import (
	"errors"
	"testing"
)

// batchesAcross is the max_in_flight of the across that runs a suite job's batches.
func batchesAcross(t *testing.T, p M, jobName string) any {
	t.Helper()

	for _, j := range asSlice(p["jobs"]) {
		job := asMap(j)
		if job["name"] != jobName {
			continue
		}

		var found any

		walkSteps(job, func(step M) {
			for _, a := range asSlice(step["across"]) {
				if v := asMap(a); v["var"] == "batch" {
					found = v["max_in_flight"]
				}
			}
		})

		if found != nil {
			return found
		}
	}

	t.Fatalf("%s: no across of batches", jobName)

	return nil
}

// A suite batches_in_flight names runs at most that many batches of a build at once; another runs all.
func TestBatchesInFlightCapsASuite(t *testing.T) {
	spec, root := fixture(t)

	p := generated(t, spec, root, map[string]any{"batches_in_flight": map[string]any{"e2e": 6}})

	if got := batchesAcross(t, p, "main-e2e"); got != 6 {
		t.Errorf("e2e: max_in_flight %v, want 6", got)
	}

	if got := batchesAcross(t, p, "main-backend"); got != "all" {
		t.Errorf("backend: max_in_flight %v, want all", got)
	}

	if got := batchesAcross(t, generated(t, spec, root, nil), "main-e2e"); got != "all" {
		t.Errorf("without the key: max_in_flight %v, want all", got)
	}

	for _, bad := range []map[string]any{{"e2e2": 6}, {"e2e": 0}, {"e2e": -1}} {
		if _, err := GenerateWith(spec, root, map[string]any{"batches_in_flight": bad}); !errors.Is(err, ErrPlacement) {
			t.Errorf("%v: %v", bad, err)
		}
	}
}
