package concourse

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/sideways-works/pipelinegen/plugin"
)

func TestATrainRunIsSweptByItsTrainAndHandedOnAsAForgesChange(t *testing.T) {
	spec, root := fixture(t)

	for i, r := range spec.Runs {
		if r.Trigger.Kind == "pull_requests" {
			spec.Runs[i].Trigger = plugin.SpecTrigger{Kind: plugin.TriggerTrain, Base: r.Trigger.Base, Labels: []string{"train"}, SweepEvery: "5m",
				Train: &plugin.SpecTrain{Run: "main", LandToken: "land_token"}}
		}
	}

	p, err := Generate(spec, root)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(text(t, p), "type: github-pr") || findJob(p, "plan-pr") != nil {
		t.Fatal("a train's run has a pull request resource or a planning job")
	}

	if planned := findResource(p, "planned-pr"); planned["type"] != "mock" {
		t.Fatalf("hand-off %v", planned)
	}

	if timer, _ := findResource(p, "sweep-pr-timer")["source"].(M); timer["interval"] != "5m" { //nolint:errcheck // checked by its field
		t.Errorf("the train's timer %v", timer)
	}

	sweep := text(t, findJob(p, "sweep-pr"))
	if !regexp.MustCompile(`- train\n`).MatchString(sweep) || !regexp.MustCompile(`- sweep-write\n\s*- --forge\n\s*- --train\n`).MatchString(sweep) ||
		!strings.Contains(sweep, "file: handoffs/((.:handoff))/run.json") {
		t.Errorf("the train's job:\n%s", sweep)
	}

	groups, _ := p["groups"].([]any) //nolint:errcheck // checked by what it holds

	for _, g := range groups {
		if m, ok := g.(M); ok && m["name"] == "pr" && strings.Contains(text(t, m), "plan-pr") {
			t.Errorf("the train's group names no planning job: %v", m)
		}
	}
}

func TestATrainsJobHandsOnWhatItListedAsItIs(t *testing.T) {
	dir := t.TempDir()
	runJSON := `{"run":"train","change":"train-1","commit":"0123456789abcdef0123456789abcdef01234567","train":1}` + "\n"

	writeTestFile(t, filepath.Join(dir, "sweep", "handoff", "train-1", "run.json"), runJSON)
	// a pipelinegen that would refuse unplanned --still for a train
	writeFakeTool(t, dir, "#!/bin/sh\nexit 3\n")
	mustStep(t, dir, append(os.Environ(), "PIPELINEGEN_RUN=train"), "sweep-write", "--forge", "--train")

	if data, err := os.ReadFile(filepath.Join(dir, "handoffs", "train-1", "run.json")); err != nil || string(data) != runJSON {
		t.Fatalf("handed on %q %v", data, err)
	}

	if data, err := os.ReadFile(filepath.Join(dir, "handoffs", "list.json")); err != nil || strings.TrimSpace(string(data)) != `["train-1"]` {
		t.Fatalf("the list %q %v", data, err)
	}
}

func TestATrainsStepOpensItsGateWhenItListedACandidate(t *testing.T) {
	for listed, gate := range map[bool]string{true: `["1"]`, false: `[]`} {
		dir := t.TempDir()

		script := "#!/bin/sh\n[ \"$1 $2 $3\" = \"train --run train\" ] || exit 9\n"
		if listed {
			script += "mkdir -p sweep/plan/train-1 && echo '{}' > sweep/plan/train-1/run.json\n"
		}

		// Concourse makes the step's outputs
		if err := os.MkdirAll(filepath.Join(dir, "gate"), 0o750); err != nil {
			t.Fatal(err)
		}

		writeFakeTool(t, dir, script)
		mustStep(t, dir, append(os.Environ(), "PIPELINEGEN_RUN=train"), "train")

		if data, err := os.ReadFile(filepath.Join(dir, "gate", "gate.json")); err != nil || strings.TrimSpace(string(data)) != gate {
			t.Errorf("listed %v: gate %q %v", listed, data, err)
		}
	}
}
