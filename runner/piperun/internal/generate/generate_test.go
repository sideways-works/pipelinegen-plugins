package generate

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sideways-works/pipelinegen/plugin"
	"go.yaml.in/yaml/v3"
)

var update = flag.Bool("update", false, "write the golden file anew")

func fixture(t *testing.T) (plugin.Spec, Settings) {
	t.Helper()

	var s plugin.Spec

	data, err := os.ReadFile("testdata/spec.json")
	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}

	var config map[string]any

	data, err = os.ReadFile("testdata/config.json")
	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}

	set, err := ReadSettings(config)
	if err != nil {
		t.Fatal(err)
	}

	return s, set
}

// generated is the file of the spec, and its text with the config's include merged in.
func generated(t *testing.T, s plugin.Spec, set Settings) (File, []byte) {
	t.Helper()

	f, _, err := Generate(s, set)
	if err != nil {
		t.Fatal(err)
	}

	fragment, err := ReadInclude("testdata", set.Include)
	if err != nil {
		t.Fatal(err)
	}

	text, err := Text(f, fragment)
	if err != nil {
		t.Fatal(err)
	}

	return f, text
}

func TestThePipelineIsTheGoldenOne(t *testing.T) {
	s, set := fixture(t)
	_, text := generated(t, s, set)

	golden := filepath.Join("testdata", "piperun.golden.yaml")

	if *update {
		if err := os.WriteFile(golden, text, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(text, want) {
		t.Fatalf("the pipeline differs from %s; go test -update writes it anew", golden)
	}

	if _, again := generated(t, s, set); !bytes.Equal(text, again) {
		t.Fatal("the same spec gave other bytes")
	}
}

// piperun validate, when it is on PATH, finds no problem in the file, with the include and without.
func TestPiperunValidatesTheFile(t *testing.T) {
	bin, err := exec.LookPath("piperun")
	if err != nil {
		t.Skip("no piperun on PATH to validate with")
	}

	s, set := fixture(t)
	f, merged := generated(t, s, set)

	alone, err := Text(f, nil)
	if err != nil {
		t.Fatal(err)
	}

	// a pull request's run on an integration's pr event
	set.Integration = "github"
	s.Runs[2].Trigger.LabelsWithout = nil
	_, integration := generated(t, s, set)

	// a suite's image in the registry service, through an image node
	s, set = fixture(t)
	set.Images["node"] = Image{Name: registryNode}
	set.Images["ci"] = Image{Name: registryPlanner}
	set.Planner.Image, set.Planner.Pinned = "ci", "golang"
	_, registry := generated(t, s, set)

	for name, text := range map[string][]byte{"merged": merged, "alone": alone, "integration": integration, "registry": registry} {
		file := filepath.Join(t.TempDir(), FileName)
		if err := os.WriteFile(file, text, 0o600); err != nil {
			t.Fatal(err)
		}

		out, err := exec.CommandContext(t.Context(), bin, "validate", file).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "no problems") {
			t.Errorf("%s: piperun validate: %v\n%s", name, err, out)
		}
	}
}

// A suite's batches are a matrix of its parallel batches (4 unless set, no matrix for one), numbered
// from 0 as pipelinegen numbers them, whose step
// ends running the CI program on the batch pipelinegen dealt it, and the suite's last job, named after
// the suite, waits for the batches however they ended.
func TestEverySuiteRunsInItsBatches(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	parallel := map[string]int{}
	for _, su := range s.Suites {
		parallel[su.Name] = su.Parallel
	}

	for _, r := range s.Runs {
		p := f.Pipelines[r.Name]

		for _, rs := range r.Suites {
			job, ok := p.Jobs[rs.Suite+batchesSuffix]
			if !ok {
				t.Errorf("%s: no job %s%s", r.Name, rs.Suite, batchesSuffix)

				continue
			}

			n := cmp.Or(set.Batches[rs.Suite], parallel[rs.Suite], defaultParallel)

			var want []string
			for i := 0; i < n && n > 1; i++ {
				want = append(want, strconv.Itoa(i))
			}

			if !slices.Equal(job.Matrix[matrixKey], want) || (n == 1) != (job.Matrix == nil) {
				t.Errorf("%s/%s: matrix %v, want batches %v", r.Name, rs.Suite, job.Matrix, want)
			}

			st := job.Steps[len(job.Steps)-1]

			last := strings.Split(strings.TrimSpace(st.Shell), "\n")
			if got := last[len(last)-1]; got != "./ci-bin/ci batch "+rs.Suite+" /ci" {
				t.Errorf("%s/%s: the step's last line is %q", r.Name, rs.Suite, got)
			}

			if !slices.Equal(st.Tools, []string{toolPipelinegen}) || strings.Contains(st.Shell, "--of") || strings.Contains(st.Shell, "/ci/source") {
				t.Errorf("%s/%s: tools %v, shell %s", r.Name, rs.Suite, st.Tools, st.Shell)
			}

			if !strings.Contains(st.Shell, "cp /piperun/tools/pipelinegen /ci/tools/pipelinegen\n") || st.Caches[cacheImage+st.Image] != "/ci/cache" {
				t.Errorf("%s/%s: the task directory isn't laid out: caches %v, shell %s", r.Name, rs.Suite, st.Caches, st.Shell)
			}

			end, ok := p.Jobs[rs.Suite]
			if !ok || !slices.Contains(end.After, After{Job: rs.Suite + batchesSuffix, When: whenEnded}) {
				t.Errorf("%s/%s: the suite's last job waits for %+v", r.Name, rs.Suite, end.After)
			}

			if run := end.Steps[len(end.Steps)-1].Run; !slices.Equal(run[:3], []string{tools + toolPipelinegen, "report", "suite"}) {
				t.Errorf("%s/%s: the suite's last job runs %v", r.Name, rs.Suite, run)
			}
		}
	}
}

// A batch pipelinegen didn't deal runs nothing and passes, and still leaves every output the step
// declares, empty: piperun fails a step that passes without writing one.
func TestABatchDealtNothingStillLeavesItsOutputs(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	for _, r := range s.Runs {
		for _, rs := range r.Suites {
			st := f.Pipelines[r.Name].Jobs[rs.Suite+batchesSuffix].Steps[1]
			dir := t.TempDir()

			if err := os.MkdirAll(filepath.Join(dir, dealtInput, "batches", "0"), 0o750); err != nil {
				t.Fatal(err)
			}

			cmd := exec.CommandContext(t.Context(), "sh", "-ec", st.Shell)
			cmd.Dir = dir

			cmd.Env = append(os.Environ(), envMatrix+"=3")

			if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "dealt no batch 3: nothing to run") {
				t.Fatalf("%s/%s: %v\n%s", r.Name, rs.Suite, err, out)
			}

			for name, out := range st.Outputs {
				if fi, err := os.Stat(filepath.Join(dir, out)); err != nil || !fi.IsDir() {
					t.Errorf("%s/%s: output %s at %s isn't left: %v", r.Name, rs.Suite, name, out, err)
				}
			}
		}
	}
}

// A batch's end is a hook piperun runs as a task of its own, with the step's outputs put back where
// the step left them beside a fresh checkout, and in a pull request's build only as a pinned tool: it
// runs pipelinegen with no shell, naming the batch by the matrix's variable and the checkout as the
// slices' tree.
func TestABatchEndsInAPinnedHookFromTheStepsOutputs(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	for _, r := range s.Runs {
		for _, rs := range r.Suites {
			job := f.Pipelines[r.Name].Jobs[rs.Suite+batchesSuffix]
			st := job.Steps[len(job.Steps)-1]

			if want := map[string]string{"result": ".pipelinegen/batch/result", "coverage": ".pipelinegen/batch/coverage"}; !maps.Equal(st.Outputs, want) {
				t.Errorf("%s/%s: the step's outputs are %v, want %v", r.Name, rs.Suite, st.Outputs, want)
			}

			if job.Hooks == nil || len(job.Hooks.Always) != 1 {
				t.Fatalf("%s/%s: hooks %+v", r.Name, rs.Suite, job.Hooks)
			}

			end := job.Hooks.Always[0]

			want := []string{"/piperun/tools/pipelinegen", "report", "batch-end", "--batches", "pipelinegen/batches", "--result", ".pipelinegen/batch/result", "--source", "."}
			if rs.Records {
				want = append(want, "--tools", "tools")
			}

			if !slices.Equal(end.Run, want) || end.Shell != "" || end.Trust != trustPinned {
				t.Errorf("%s/%s: the batch's end runs %v, shell %q, trust %q", r.Name, rs.Suite, end.Run, end.Shell, end.Trust)
			}

			batch := map[bool][2]string{true: {"PIPELINEGEN_BATCH_FROM", "PIPERUN_MATRIX_BATCH"}, false: {"PIPELINEGEN_BATCH", "0"}}[job.Matrix != nil]
			if end.Env[batch[0]] != batch[1] {
				t.Errorf("%s/%s: the batch's end has %s=%q, want %q", r.Name, rs.Suite, batch[0], end.Env[batch[0]], batch[1])
			}
		}
	}
}

// The program is built by ci-build alone, in Bazel's cache, and reaches the batches as ci-build's
// output; a batch waits for ci-build and the plan, and its step mounts no Bazel.
func TestBatchesRunTheProgramBuiltOnce(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	if c, ok := f.Caches[cacheBazel]; !ok || c.Shared == nil || *c.Shared {
		t.Errorf("caches.%s: Bazel's cache is declared and kept on its worker", cacheBazel)
	}

	for pname, p := range f.Pipelines {
		build := p.Jobs[jobBuild]
		built := false

		for _, st := range build.Steps {
			if st.Outputs[outProgram] == dirProgram && strings.Contains(st.Shell, "build //ci") && slices.Contains(st.Tools, toolBazelisk) {
				_, built = st.Caches[cacheBazel]
			}
		}

		if !built {
			t.Errorf("%s/%s builds no program with the pinned Bazelisk in its cache", pname, jobBuild)
		}

		for jname, job := range p.Jobs {
			for _, st := range append(slices.Clone(job.Steps), hooksOf(job)...) {
				if _, ok := st.Caches[cacheBazel]; ok && jname != jobBuild {
					t.Errorf("%s/%s mounts Bazel's cache", pname, jname)
				}
			}

			if !strings.HasSuffix(jname, batchesSuffix) {
				continue
			}

			deals := jobPlan
			if _, ok := p.Jobs[jobWrite]; ok {
				deals = jobWrite
			}

			if !slices.Equal(job.After, []After{{Job: deals}, {Job: jobBuild}}) || job.Inputs[dirProgram].Artifact != jobBuild+"/"+outProgram {
				t.Errorf("%s/%s: after %v, inputs %v", pname, jname, job.After, job.Inputs)
			}

			if strings.Contains(job.Steps[1].Shell, "bazel") {
				t.Errorf("%s/%s runs Bazel", pname, jname)
			}
		}
	}
}

func hooksOf(j Job) []Step {
	if j.Hooks == nil {
		return nil
	}

	return slices.Concat(j.Hooks.Failed, j.Hooks.Stopped, j.Hooks.Always)
}

// A plan job that failed or was stopped ends every suite of its run, so no status it posted stays
// pending: no suite's job starts after it.
func TestAFailedOrStoppedPlanEndsEverySuite(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	for _, r := range s.Runs {
		h := f.Pipelines[r.Name].Jobs[jobPlan].Hooks
		if h == nil || len(h.Failed) != len(r.Suites) || !slices.EqualFunc(h.Failed, h.Stopped, func(a, b Step) bool { return slices.Equal(a.Run, b.Run) }) {
			t.Fatalf("%s: plan hooks %+v", r.Name, h)
		}

		for i, rs := range r.Suites {
			st := h.Failed[i]
			want := []string{tools + toolPipelinegen, "report", "suite", "--root", ".", "--batches", dealtDir + "/" + rs.Suite + "/batches"}

			if !slices.Equal(st.Run, want) || st.Env[envSuite] != rs.Suite || st.Trust != trustPinned || st.Secrets["PIPELINEGEN_REPORT_TOKEN"] == "" {
				t.Errorf("%s: the end of %s after a failed plan: %+v", r.Name, rs.Suite, st)
			}
		}
	}
}

// A run that hands commits on starts a suite's jobs only when its plan handed this one on; every run
// starts a suite's batches only when the plan dealt the suite something.
func TestTheSuitesFollowThePlansGates(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	main, nightly := f.Pipelines["main"], f.Pipelines["nightly"]

	if v := main.Jobs[jobPlan].Steps[1].Values["handoff"]; v.Path != handoffDir+"/gate.json" || !slices.Contains(main.Jobs[jobPlan].Steps[1].Run, "--gate") {
		t.Errorf("main's plan hands nothing on: %+v", main.Jobs[jobPlan].Steps[1])
	}

	if _, ok := nightly.Jobs[jobPlan].Steps[1].Values["handoff"]; ok || slices.Contains(nightly.Jobs[jobPlan].Steps[1].Run, "--gate") {
		t.Error("a timer's plan hands on")
	}

	if got := main.Jobs["go"].If; got != "values.plan.handoff.length > 0" {
		t.Errorf("main's go if %q", got)
	}

	if got := nightly.Jobs["go"].If; got != "" {
		t.Errorf("nightly's go if %q", got)
	}

	for _, p := range []Pipeline{main, nightly} {
		for n, j := range p.Jobs {
			if suite, ok := strings.CutSuffix(n, batchesSuffix); ok && j.If != "values.plan."+gateValue(suite)+".length > 0" {
				t.Errorf("%s if %q", n, j.If)
			}
		}
	}

	deals := 0

	for _, st := range main.Jobs[jobPlan].Steps[2:] {
		deals++

		args := strings.Join(st.Run, " ")
		if st.Shell != "" || st.Trust != trustPinned || !strings.Contains(args, " deal --run main ") ||
			!strings.Contains(args, "--handoff "+handoffDir+"/gate.json") || !strings.Contains(args, "--most ") {
			t.Errorf("deal: %+v", st)
		}
	}

	for _, st := range nightly.Jobs[jobPlan].Steps[2:] {
		if slices.Contains(st.Run, "--handoff") {
			t.Errorf("a timer's deal follows a hand-off: %v", st.Run)
		}
	}

	if deals != 3 {
		t.Errorf("main deals %d suites", deals)
	}
}

// A stopped or superseded build ends its run in the pipeline's stopped hook, as no suite's last job
// starts after a stop: pinned, with the run's writing tokens, the commit taken from the build's
// checkout on a branch and fetched from the remote for a pull request, whose code it never reads.
func TestAStoppedBuildEndsItsRun(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	for _, r := range s.Runs {
		h := f.Pipelines[r.Name].Hooks
		if h == nil || len(h.Stopped) != 1 {
			t.Fatalf("%s: build hooks %+v", r.Name, h)
		}

		st := h.Stopped[0]
		pinned(t, f, r.Name+"'s stopped hook", Job{Trust: trustPinned, Steps: []Step{st}})

		want := []string{tools + toolPipelinegen, "end", "--run", r.Name, "--trigger", "."}
		if r.Name == "pr" {
			want = []string{tools + toolPipelinegen, "end", "--run", r.Name, "--trigger", changeDir, "--fetch", set.Resource.Remote}
		}

		if !slices.Equal(st.Run, want) || st.Trust != trustPinned || !f.Secrets[st.Secrets["PIPELINEGEN_REPORT_TOKEN"]].Writes {
			t.Errorf("%s: the stopped hook %+v", r.Name, st)
		}
	}
}

// A step that holds a secret which writes is one of pipelinegen's own: it runs in the planner's image
// and calls pipelinegen alone, never the CI program or a file of the checkout.
func TestOnlyPipelinegensStepsHoldAWritingSecret(t *testing.T) {
	s, set := fixture(t)
	s.SSHKeys = map[string]string{"read": "ssh_read", "store": "ssh_store"}
	s.Store = &plugin.SpecStore{Plugin: "s3", Write: plugin.SpecKey{AccessKeyID: "store_id", SecretAccessKey: "store_secret"}}
	s.Plans = &plugin.SpecPlans{AccessKeyID: "plans_id", SecretAccessKey: "plans_secret"}

	f, _ := generated(t, s, set)

	for _, v := range []string{"github_store", "github_report", "ssh_store", "store_id", "plans_secret"} {
		if !f.Secrets[v].Writes {
			t.Errorf("%s doesn't write", v)
		}
	}

	for _, v := range []string{"github_read", "ssh_read", "web_test_key"} {
		if f.Secrets[v].Writes {
			t.Errorf("%s writes", v)
		}
	}

	for pname, p := range f.Pipelines {
		jobs := maps.Clone(p.Jobs)
		if p.Hooks != nil {
			jobs["(build hooks)"] = Job{Steps: p.Hooks.Stopped}
		}

		for jname, j := range jobs {
			for _, st := range append(slices.Clone(j.Steps), hooksOf(j)...) {
				writes := false

				for _, v := range st.Secrets {
					writes = writes || f.Secrets[v].Writes
				}

				if !writes {
					continue
				}

				own := st.Image == set.Planner.Image && slices.Equal(st.Tools[:1], []string{toolPipelinegen})
				if len(st.Run) > 0 {
					own = own && st.Run[0] == tools+toolPipelinegen && st.Trust == trustPinned
				}

				if !own || strings.Contains(st.Shell, "./") || strings.Contains(st.Shell, "ci-bin") {
					t.Errorf("%s/%s: a step that isn't pipelinegen's holds %v", pname, jname, st.Secrets)
				}
			}
		}
	}

	plan := f.Pipelines["main"].Jobs[jobPlan].Steps[1]
	if plan.Secrets[plugin.EnvPlansAccessKeyID] != "plans_id" || plan.Secrets[plugin.EnvStoreAccessKeyID] != "store_id" {
		t.Errorf("plan's secrets %v", plan.Secrets)
	}

	end := f.Pipelines["main"].Jobs["go"].Steps[1]
	if _, ok := end.Secrets[plugin.EnvPlansAccessKeyID]; ok || end.Secrets["PIPELINEGEN_SSH_KEY_STORE"] != "ssh_store" {
		t.Errorf("the end's secrets %v", end.Secrets)
	}

	batch := f.Pipelines["main"].Jobs["web"+batchesSuffix].Steps[1]
	if len(batch.Secrets) != 1 || batch.Secrets["API_KEY"] != "web_test_key" {
		t.Errorf("web's batch holds %v", batch.Secrets)
	}

	// one token for every purpose is GITHUB_TOKEN, which writes, and which no pull request's plan may hold
	s.GitHub.Tokens = nil
	s.Runs = s.Runs[:2]
	f, _ = generated(t, s, set)

	if got := f.Pipelines["main"].Jobs["go"].Steps[1].Secrets[envOneToken]; got != "github_store" || !f.Secrets[got].Writes {
		t.Errorf("one token: %v", f.Pipelines["main"].Jobs["go"].Steps[1].Secrets)
	}
}

// A suite that runs containers nests them, never privileged, and only a suite the config names gets
// a device.
func TestASuiteNestsAndOpensItsDevicesWithoutPrivilege(t *testing.T) {
	s, set := fixture(t)
	f, text := generated(t, s, set)

	if bytes.Contains(text, []byte("privileged")) {
		t.Fatal("a step is privileged")
	}

	main := f.Pipelines["main"]

	for suite, want := range map[string]struct {
		nested  bool
		devices []string
	}{"go": {}, "web": {nested: true}, "sandboxes": {nested: true, devices: []string{"/dev/kvm"}}} {
		st := main.Jobs[suite+batchesSuffix].Steps[1]
		if st.Nested != want.nested || !slices.Equal(st.Devices, want.devices) {
			t.Errorf("%s: nested %v, devices %v", suite, st.Nested, st.Devices)
		}
	}
}

func TestEveryJobStartsOnItsRunsTriggerWithATimeLimit(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	for pname, p := range f.Pipelines {
		for jname, job := range p.Jobs {
			if len(job.On) != 1 || p.Triggers[job.On[0]].Uses == "" || len(p.Triggers) != 1 {
				t.Errorf("%s/%s starts on %v of %v", pname, jname, job.On, p.Triggers)
			}

			if job.Timeout == "" {
				t.Errorf("%s/%s has no time limit", pname, jname)
			}
		}
	}

	trig := f.Pipelines["nightly"].Triggers["nightly"]
	if trig.Uses != "cron" || trig.With["schedule"] != "0 3 * * *" || trig.With["window"] != "60m" || trig.With["location"] != "Europe/Berlin" {
		t.Fatalf("nightly trigger %+v", trig)
	}

	if c := f.Pipelines["main"].Triggers["push"]; c.Uses != "git" || c.With["mode"] != "continuous" {
		t.Fatalf("main trigger %+v", c)
	}

	main := f.Pipelines["main"]

	for job, want := range map[string]string{"sandboxes" + batchesSuffix: "260m", "web" + batchesSuffix: "65m", "go": "20m", jobPlan: "80m", jobBuild: "1h"} {
		if got := main.Jobs[job].Timeout; got != want {
			t.Errorf("%s timeout %q, want %q", job, got, want)
		}
	}

	if got := main.Jobs["go"+batchesSuffix].Steps[1].Env["BAZELISK_HOME"]; got != "/ci/cache/bazelisk" {
		t.Fatalf("go's BAZELISK_HOME %q: {cache} is the batch's cache", got)
	}
}

// The fragment's job after the suites waits for their last jobs, the ones named after them.
func TestAJobAfterASuiteWaitsForItsEnd(t *testing.T) {
	s, set := fixture(t)
	_, text := generated(t, s, set)

	var got File
	if err := yaml.Unmarshal(text, &got); err != nil {
		t.Fatal(err)
	}

	main := got.Pipelines["main"]

	for _, a := range main.Jobs["deploy"].After {
		if end := main.Jobs[a.Job]; len(end.Steps) < 2 || !slices.Contains(end.Steps[1].Run, "suite") {
			t.Errorf("deploy waits for %s, which isn't a suite's end", a.Job)
		}
	}
}

func TestWhatPiperunCantRunIsRefusedByName(t *testing.T) {
	for name, change := range map[string]func(*plugin.Spec, *Settings){
		"a suite with nothing to run": func(s *plugin.Spec, _ *Settings) { s.Suites[0].Steps = nil },
		"a forge's changes": func(s *plugin.Spec, _ *Settings) {
			s.Runs[0].Trigger = plugin.SpecTrigger{Kind: plugin.TriggerPullRequests, Base: "main", Forge: "forgejo"}
		},
		"a pull request's plan reading with a writing token": func(s *plugin.Spec, _ *Settings) {
			s.Runs[0].Trigger = plugin.SpecTrigger{Kind: plugin.TriggerPullRequests, Base: "main"}
			s.GitHub.Tokens[plugin.PurposeRead] = s.GitHub.Tokens[plugin.PurposeStore]
		},
		"a pull request's run that records": func(s *plugin.Spec, _ *Settings) { s.Runs[2].Suites[0].Records = true },
		"a suite named as a pull request's write": func(s *plugin.Spec, _ *Settings) {
			s.Runs[0].Trigger = plugin.SpecTrigger{Kind: plugin.TriggerPullRequests, Base: "main"}
			s.Suites[0].Name, s.Runs[0].Suites[0].Suite, s.Runs[1].Suites[0].Suite = jobWrite, jobWrite, jobWrite
		},
		"an unknown image": func(s *plugin.Spec, _ *Settings) { s.Suites[0].Image = "rust" },
		"a whole-suite check": func(s *plugin.Spec, _ *Settings) {
			s.Suites[0].WholeSuite = []plugin.SpecWholeSuite{{Name: "cover", Task: "ci/cover.yml"}}
		},
		"a prepare in another image": func(s *plugin.Spec, _ *Settings) { s.Suites[2].Steps.PrepareImage = "golang" },
		"more batches than a matrix": func(s *plugin.Spec, _ *Settings) { s.Suites[0].Parallel = maxMatrix + 1 },
		"batches for no suite":       func(_ *plugin.Spec, set *Settings) { set.Batches = map[string]int{"rust": 8} },
		"a pull credential that writes": func(s *plugin.Spec, set *Settings) {
			im := set.Images["node"]
			im.Credential = s.GitHub.Tokens[plugin.PurposeStore]
			set.Images["node"] = im
		},
		"a param of pipelinegen's": func(s *plugin.Spec, _ *Settings) {
			s.Runs[0].Suites[0].Params = map[string]string{envBatch: "9"}
		},
		"no time limit": func(s *plugin.Spec, _ *Settings) { s.Runs[0].Suites[0].Minutes = 0 },
		"no bazelisk":   func(s *plugin.Spec, _ *Settings) { s.Tools = s.Tools[:1] },
		"bazelisk by sums alone": func(s *plugin.Spec, _ *Settings) {
			s.Tools[1].SHA256, s.Tools[1].Sums = "", strings.Repeat("a", 64)
		},
		"pipelinegen by sums alone": func(s *plugin.Spec, _ *Settings) {
			s.Tools[0].SHA256, s.Tools[0].Sums = "", strings.Repeat("a", 64)
		},
		"pipelinegen by commit": func(s *plugin.Spec, _ *Settings) {
			s.Tools[0].Version, s.Tools[0].SHA256, s.Tools[0].Commit = "", "", strings.Repeat("a", 40)
		},
		"no pipelinegen":                      func(s *plugin.Spec, _ *Settings) { s.Tools = s.Tools[1:] },
		"a pipelinegen without end --trigger": func(s *plugin.Spec, _ *Settings) { s.Tools[0].Version = "v0.13.0-rc.29" },
		"a recording run on a pipelinegen whose batch end fetches no correlator": func(s *plugin.Spec, _ *Settings) { s.Tools[0].Version = "v0.13.0-rc.41" },
		"a device for no suite": func(_ *plugin.Spec, set *Settings) { set.Devices = map[string][]string{"rust": {"/dev/kvm"}} },
		"a suite named as the trigger": func(s *plugin.Spec, _ *Settings) {
			s.Suites[0].Name, s.Runs[0].Suites[0].Suite, s.Runs[1].Suites[0].Suite = "push", "push", "push"
		},
		"a suite named as the plan": func(s *plugin.Spec, _ *Settings) {
			s.Suites[0].Name, s.Runs[0].Suites[0].Suite, s.Runs[1].Suites[0].Suite = jobPlan, jobPlan, jobPlan
		},
		"two suites of one gate value": func(s *plugin.Spec, _ *Settings) {
			s.Suites = append(s.Suites, s.Suites[0], s.Suites[0])
			s.Suites[3].Name, s.Suites[4].Name = "a-b", "a_b"
			s.Runs[0].Suites = append(s.Runs[0].Suites, plugin.SpecRunSuite{Suite: "a-b", Minutes: 5}, plugin.SpecRunSuite{Suite: "a_b", Minutes: 5})
		},
		"prepare and batch secrets apart": func(s *plugin.Spec, _ *Settings) {
			s.Runs[0].Suites[2].Secrets.Prepare = map[string]string{"API_KEY": "other"}
		},
		"a batch secret that writes": func(s *plugin.Spec, _ *Settings) {
			s.Runs[2].Suites[2].Secrets.Batch = map[string]string{"TOKEN": "github_store"}
		},
		"a batch secret declared writing": func(_ *plugin.Spec, set *Settings) {
			set.Secrets.Declare = map[string]map[string]any{"web_test_key": {"from": "github-app", "permissions": map[string]any{"contents": "write"}}}
		},
		"a declaration no step holds": func(_ *plugin.Spec, set *Settings) {
			set.Secrets.Declare = map[string]map[string]any{"deploy_hook": {"from": "sealed", "key": "deploy_hook"}}
		},
		"pipelinegen's token declared read-only": func(s *plugin.Spec, set *Settings) {
			set.Secrets.Declare = map[string]map[string]any{s.GitHub.Tokens[plugin.PurposeStore]: {"from": "github-app", "permissions": map[string]any{"contents": "read"}}}
		},
		"two runs writing one pipeline": func(_ *plugin.Spec, set *Settings) { set.Pipelines = map[string]string{"nightly": "main"} },
		"a pipeline name for no run":    func(_ *plugin.Spec, set *Settings) { set.Pipelines = map[string]string{"release": "release"} },
	} {
		s, set := fixture(t)
		change(&s, &set)

		if _, _, err := Generate(s, set); !errors.Is(err, ErrSpec) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheConfigsPinOfBazeliskWins(t *testing.T) {
	s, set := fixture(t)
	s.Tools = s.Tools[:1]
	set.Program.Bazelisk = &Bazelisk{Version: "v1.31.0", SHA256: strings.Repeat("b", 64)}

	f, _, err := Generate(s, set)
	if err != nil {
		t.Fatal(err)
	}

	want := Tool{URL: "https://github.com/bazelbuild/bazelisk/releases/download/v1.31.0/bazelisk-linux-amd64", SHA256: strings.Repeat("b", 64)}
	if got := f.Tools[toolBazelisk]; got != want {
		t.Fatalf("tool %+v", got)
	}

	want = Tool{URL: "https://github.com/sideways-works/pipelinegen/releases/download/v0.13.0-rc.42/pipelinegen-linux-amd64", SHA256: s.Tools[0].SHA256}
	if got := f.Tools[toolPipelinegen]; got != want {
		t.Fatalf("pipelinegen %+v", got)
	}
}

func TestTheConfigIsReadStrictly(t *testing.T) {
	good := func() map[string]any {
		return map[string]any{
			"resource": map[string]any{"remote": "x"},
			"images":   map[string]any{"g": map[string]any{"ref": "g", "digest": "sha256:" + strings.Repeat("0", 64)}},
			"program":  map[string]any{"target": "//ci", "image": "g"},
		}
	}

	if _, err := ReadSettings(good()); err != nil {
		t.Fatalf("a good config: %v", err)
	}

	for name, change := range map[string]func(map[string]any){
		"an unknown key":     func(c map[string]any) { c["tags"] = []any{"x"} },
		"a key gone":         func(c map[string]any) { c["pipelinegen"] = map[string]any{"version": "v1"} },
		"a planner's image":  func(c map[string]any) { c["planner"] = map[string]any{"image": "h"} },
		"no remote":          func(c map[string]any) { delete(c, "resource") },
		"no program":         func(c map[string]any) { delete(c, "program") },
		"a program's image":  func(c map[string]any) { c["program"] = map[string]any{"target": "//ci", "image": "h"} },
		"a shell for target": func(c map[string]any) { c["program"] = map[string]any{"target": "//ci; rm -rf /", "image": "g"} },
		"a bazelisk pin": func(c map[string]any) {
			c["program"] = map[string]any{"target": "//ci", "image": "g", "bazelisk": map[string]any{"version": "1.30.0"}}
		},
		"an image digest": func(c map[string]any) {
			c["images"] = map[string]any{"g": map[string]any{"ref": "g", "digest": "latest"}}
		},
		"a secret backend": func(c map[string]any) { c["secrets"] = map[string]any{"from": "vault"} },
		"a device":         func(c map[string]any) { c["devices"] = map[string]any{"go": []any{"/dev/sda"}} },
		"an include out":   func(c map[string]any) { c["include"] = "../other/piperun.yaml" },
		"an include root":  func(c map[string]any) { c["include"] = "/etc/piperun.yaml" },
		"an integration":   func(c map[string]any) { c["integration"] = "Git Hub" },
		"no batches":       func(c map[string]any) { c["batches"] = map[string]any{"go": 0} },
		"too many batches": func(c map[string]any) { c["batches"] = map[string]any{"go": maxMatrix + 1} },
		"a pull credential": func(c map[string]any) {
			c["images"] = map[string]any{"g": map[string]any{"ref": "g", "digest": "sha256:" + strings.Repeat("0", 64), "credential": "Read Token"}}
		},
	} {
		c := good()
		change(c)

		if _, err := ReadSettings(c); !errors.Is(err, ErrSettings) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The include's fragment merges into the file: what only it sets is added after the file's own, and
// version stays first.
func TestTheIncludeMergesIn(t *testing.T) {
	s, set := fixture(t)
	_, text := generated(t, s, set)

	if !bytes.HasPrefix(bytes.SplitN(text, []byte("\n"), 2)[1], []byte("version: 2\n")) {
		t.Fatalf("version isn't first:\n%s", text)
	}

	var got File
	if err := yaml.Unmarshal(text, &got); err != nil {
		t.Fatal(err)
	}

	deploy, ok := got.Pipelines["main"].Jobs["deploy"]
	if !ok || !slices.Equal(deploy.After, []After{{Job: "go"}, {Job: "web"}}) || !got.Secrets["deploy_hook"].Writes {
		t.Fatalf("the fragment's deploy job and secret: %+v, %+v", deploy, got.Secrets)
	}

	if _, ok := got.Pipelines["main"].Jobs["go"]; !ok {
		t.Fatal("the file's own jobs are gone")
	}
}

func TestAnIncludeThatDisagreesIsRefused(t *testing.T) {
	s, set := fixture(t)

	f, _, err := Generate(s, set)
	if err != nil {
		t.Fatal(err)
	}

	for name, fragment := range map[string]string{
		"another digest":     "images:\n  golang: {ref: golang:1.27.4, digest: \"sha256:" + strings.Repeat("2", 64) + "\"}\n",
		"another time limit": "pipelines:\n  main:\n    jobs:\n      go: {timeout: 2h}\n",
		"another version":    "version: 3\n",
		"a merge key":        "base: &b {x: 1}\npipelines:\n  main:\n    <<: *b\n",
		"a key twice":        "version: 2\nversion: 2\n",
		"no mapping":         "- version\n",
	} {
		if _, err := Text(f, []byte(fragment)); !errors.Is(err, ErrInclude) {
			t.Errorf("%s: %v", name, err)
		}
	}

	if _, err := Text(f, []byte("pipelines:\n  main:\n    jobs:\n      go: {timeout: 20m}\n")); err != nil {
		t.Errorf("a key both set alike: %v", err)
	}
}

func TestAnIncludeOutOfTheRepositoryIsRefused(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "piperun.yaml")

	if err := os.WriteFile(outside, []byte("version: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outside, filepath.Join(root, "linked.yaml")); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"linked.yaml", "../piperun.yaml", "missing.yaml"} {
		if _, err := ReadInclude(root, name); !errors.Is(err, ErrInclude) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Runs named for this runner (piperun-main beside a Concourse runner's main) write the pipelines the
// config's pipelines names, and the include's pipelines.main merges into the run's that writes it;
// pipelinegen's steps still name the run.
func TestARunWritesThePipelineTheConfigNames(t *testing.T) {
	s, set := fixture(t)
	for i := range s.Runs {
		s.Runs[i].Name = "piperun-" + s.Runs[i].Name
	}

	set.Pipelines = map[string]string{"piperun-main": "main", "piperun-nightly": "nightly", "piperun-pr": "pr"}

	f, text := generated(t, s, set)
	if got := slices.Sorted(maps.Keys(f.Pipelines)); !slices.Equal(got, []string{"main", "nightly", "pr"}) {
		t.Fatalf("pipelines %v, want main, nightly and pr", got)
	}

	if !strings.Contains(string(text), "      deploy:\n") || !strings.Contains(string(text), "PIPELINEGEN_RUN: piperun-main\n") {
		t.Errorf("the include's deploy or the run's name is missing:\n%s", text)
	}

	if _, err := ReadSettings(map[string]any{"resource": map[string]any{"remote": "https://example.com/r.git"}, "program": map[string]any{"target": "//ci", "image": "golang"},
		"images": map[string]any{"golang": map[string]any{"ref": "golang:1", "digest": "sha256:" + strings.Repeat("a", 64)}}, "pipelines": map[string]any{"main": "Main!"}}); !errors.Is(err, ErrSettings) {
		t.Errorf("a pipeline name piperun refuses: %v", err)
	}
}

// pinned checks piperun's rules for a pinned job: every step and hook a pinned tool's run in a declared
// image, no checkout, shell or cache, and only artifacts as inputs.
func pinned(t *testing.T, f File, name string, j Job) {
	t.Helper()

	if j.Trust != trustPinned {
		t.Errorf("%s isn't pinned", name)
	}

	for in, i := range j.Inputs {
		if i.Artifact == "" {
			t.Errorf("%s: input %s isn't an artifact", name, in)
		}
	}

	for _, st := range append(slices.Clone(j.Steps), hooksOf(j)...) {
		_, declared := f.Images[st.Image]

		if st.Uses != "" || st.Shell != "" || len(st.Caches) > 0 || len(st.Run) == 0 || !strings.HasPrefix(st.Run[0], tools) ||
			!slices.Contains(st.Tools, strings.TrimPrefix(st.Run[0], tools)) || !declared {
			t.Errorf("%s: step %q is no pinned tool's run", name, st.Name)
		}
	}
}

// A pull request's run plans where the change's code runs with only what reads, then writes the plan,
// deals, and ends each suite in pinned jobs that take the change from piperun and the remote, never
// from the change's checkout; its suites' own jobs test the head merged into the base.
func TestAPullRequestsRunWritesOnlyInPinnedJobs(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)
	p := f.Pipelines["pr"]

	trig := p.Triggers[triggerPull]
	if trig.Uses != "change" || trig.With["base"] != "main" || trig.With["forks"] != false || trig.With["rebuild_on_base"] != true ||
		trig.With["draft"] != false || fmt.Sprint(trig.With["labels_without"]) != "[wip]" {
		t.Errorf("the change trigger: %+v", trig)
	}

	plan := p.Jobs[jobPlan]
	if plan.Trust != "" || plan.Steps[0].Uses != "git" || plan.Steps[1].Outputs[outPlan] != planDir ||
		!strings.Contains(plan.Steps[1].Shell, " plan --run pr --trigger . --root . --cache "+planPath+" --out "+planDir) {
		t.Errorf("the plan: %+v", plan)
	}

	for env, v := range plan.Steps[1].Secrets {
		if f.Secrets[v].Writes {
			t.Errorf("the plan, which runs the change's code, holds %s=%s, which writes", env, v)
		}
	}

	write := p.Jobs[jobWrite]
	pinned(t, f, jobWrite, write)

	if !slices.Equal(write.After, []After{{Job: jobPlan}}) || write.Inputs[outPlan].Artifact != jobPlan+"/"+outPlan {
		t.Errorf("the write: after %v, inputs %v", write.After, write.Inputs)
	}

	for _, st := range write.Steps {
		args := strings.Join(st.Run, " ")
		if !strings.Contains(args, " --trigger "+changeDir+" --fetch "+set.Resource.Remote+" ") {
			t.Errorf("%s doesn't fetch the change: %s", st.Name, args)
		}
	}

	if args := strings.Join(write.Steps[0].Run, " "); !strings.Contains(args, " plan --run pr ") || !strings.Contains(args, " --from "+outPlan+" --gate "+handoffDir) {
		t.Errorf("the write's plan: %s", args)
	}

	if !strings.Contains(p.Jobs[jobBuild].Steps[1].Shell, tools+toolPipelinegen+" tested --run pr --trigger .\n") {
		t.Errorf("the program isn't built from the tested commit:\n%s", p.Jobs[jobBuild].Steps[1].Shell)
	}

	for _, suite := range []string{"go", "sandboxes", "web"} {
		b := p.Jobs[suite+batchesSuffix]
		if b.If != "values.write."+gateValue(suite)+".length > 0" || b.Inputs[dealtInput].Artifact != jobWrite+"/"+suite ||
			!strings.Contains(b.Steps[1].Shell, " tested --run pr --trigger . --expect "+dealtInput+"/tested\n") {
			t.Errorf("%s's batches: %+v", suite, b)
		}

		end := p.Jobs[suite]
		pinned(t, f, suite, end)

		if end.If != "values.write.handoff.length > 0" || end.Inputs[dealtInput].Artifact != jobWrite+"/"+suite ||
			end.Steps[0].Env[envRunFile] != dealtInput+"/gate/run.json" || !slices.Contains(end.Steps[0].Run, dealtInput) {
			t.Errorf("%s's end: %+v", suite, end)
		}
	}

	// a branch's run keeps its checkout for the end, which attaches a recording run's lists
	if f.Pipelines["main"].Jobs["go"].Trust != "" || f.Pipelines["main"].Jobs["go"].Steps[0].Uses != "git" {
		t.Error("a branch's suite end lost its checkout")
	}
}

// On a repository an integration imported, a pull request's run starts on the integration's pr event,
// and a filter the event can't say is refused.
func TestAPullRequestsRunOnAnIntegrationStartsOnItsPrEvent(t *testing.T) {
	s, set := fixture(t)
	set.Integration = "github"
	s.Runs[2].Trigger.LabelsWithout = nil
	s.Runs[2].Trigger.Labels = []string{"ready"}

	f, _ := generated(t, s, set)

	trig := f.Pipelines["pr"].Triggers[triggerPull]
	if trig.Uses != "github" || trig.With["event"] != "pr" || fmt.Sprint(trig.With["branches"]) != "[main]" || trig.With["forks"] != false ||
		trig.With["rebuild_on_base"] != true || trig.With["drafts"] != false || fmt.Sprint(trig.With["labels"]) != "[ready]" {
		t.Errorf("the pr trigger: %+v", trig)
	}

	if f.Pipelines["main"].Triggers["push"].Uses != "git" {
		t.Error("a branch's run left its git trigger")
	}

	for name, change := range map[string]func(*plugin.SpecTrigger){
		"labels_without": func(tr *plugin.SpecTrigger) { tr.LabelsWithout = []string{"wip"} },
		"two labels":     func(tr *plugin.SpecTrigger) { tr.Labels = []string{"a", "b"} },
		"drafts alone":   func(tr *plugin.SpecTrigger) { d := true; tr.Draft = &d },
		"a head":         func(tr *plugin.SpecTrigger) { tr.Head = "fix-*" },
	} {
		s, set := fixture(t)
		set.Integration = "github"
		s.Runs[2].Trigger.LabelsWithout = nil
		change(&s.Runs[2].Trigger)

		if _, _, err := Generate(s, set); !errors.Is(err, ErrSpec) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestADeclaredSecretIsWrittenAsTheConfigGivesIt(t *testing.T) {
	s, set := fixture(t)
	minted := map[string]any{"from": "github-app", "permissions": map[string]any{"contents": "read"}, "repositories": []any{"shop", "kit"}}
	set.Secrets.Declare = map[string]map[string]any{"web_test_key": minted}

	f, text := generated(t, s, set)

	if sec := f.Secrets["web_test_key"]; sec.Writes {
		t.Errorf("a token that only reads is held by a batch as one that writes: %+v", sec)
	}

	var back struct {
		Secrets map[string]map[string]any `yaml:"secrets"`
	}

	if err := yaml.Unmarshal(text, &back); err != nil {
		t.Fatal(err)
	}

	if got := back.Secrets["web_test_key"]; !reflect.DeepEqual(got, minted) {
		t.Errorf("declared as %v, want %v", got, minted)
	}

	if got := back.Secrets[s.GitHub.Tokens[plugin.PurposeStore]]; got["from"] != "sealed" || got["writes"] != true {
		t.Errorf("an undeclared secret is %v", got)
	}
}

// A suite of Concourse task files runs as a suite of steps does: its batches through the CI program,
// which runs the task files' scripts, its prepare in the same step and the suite's image.
func TestATaskFileSuiteRunsThroughTheProgram(t *testing.T) {
	s, set := fixture(t)
	steps, _ := generated(t, s, set)

	for _, i := range []int{0, 1, 2} {
		s.Suites[i].Steps, s.Suites[i].RunSlice = nil, "ci/tasks/"+s.Suites[i].Name+"-slice.yml"
	}

	s.Suites[2].Prepare = "ci/tasks/web-prepare.yml"
	tasks, _ := generated(t, s, set)

	for _, suite := range []string{"go", "sandboxes", "web"} {
		job := suite + batchesSuffix

		if !reflect.DeepEqual(tasks.Pipelines["main"].Jobs[job], steps.Pipelines["main"].Jobs[job]) {
			t.Errorf("%s: %+v", job, tasks.Pipelines["main"].Jobs[job])
		}
	}

	if st := tasks.Pipelines["main"].Jobs["web"+batchesSuffix].Steps[1]; !strings.HasSuffix(st.Shell, program+" batch web "+taskDir+"\n") || !st.Nested || st.Image != "node" {
		t.Errorf("web's batch: nested %v, image %s, %q", st.Nested, st.Image, st.Shell)
	}
}

// pipelinegen may deal a suite more batches than its parallel, by its batches, batch_minutes or
// batch_limit, which the spec doesn't carry: the runner config's batches sets the matrix's width and
// the most deal deals.
func TestTheMatrixIsAsWideAsTheConfigsBatches(t *testing.T) {
	s, set := fixture(t)
	set.Batches = map[string]int{"go": 24, "web": 1}
	f, _ := generated(t, s, set)
	main := f.Pipelines["main"]

	if got := main.Jobs["go"+batchesSuffix].Matrix[matrixKey]; len(got) != 24 || got[23] != "23" {
		t.Errorf("go's matrix: %v", got)
	}

	if got := main.Jobs["web"+batchesSuffix].Matrix; got != nil {
		t.Errorf("web's matrix: %v", got)
	}

	for suite, most := range map[string]string{"go": "24", "web": "1", "sandboxes": "1"} {
		run := stepNamed(t, main.Jobs[jobPlan], "deal "+suite).Run
		if i := slices.Index(run, "--most"); i < 0 || run[i+1] != most {
			t.Errorf("deal %s: %v", suite, run)
		}
	}
}

// A private image is pulled with its credential, a secret that only reads.
func TestAPrivateImageIsPulledWithItsCredential(t *testing.T) {
	s, set := fixture(t)
	im := set.Images["node"]
	im.Credential = "registry_read"
	set.Images["node"] = im
	f, _ := generated(t, s, set)

	if got := f.Images["node"].Credential; got != "registry_read" {
		t.Errorf("credential %q", got)
	}

	if got, ok := f.Secrets["registry_read"]; !ok || got.Writes || got.Key != "registry_read" {
		t.Errorf("secret %+v", got)
	}

	if got := f.Images["golang"].Credential; got != "" {
		t.Errorf("golang's credential %q", got)
	}
}

// stepNamed is the job's step of that name.
func stepNamed(t *testing.T, job Job, name string) Step {
	t.Helper()

	for _, st := range job.Steps {
		if st.Name == name {
			return st
		}
	}

	t.Fatalf("no step %q", name)

	return Step{}
}

// A run whose every build is trusted may give a suite's batches a secret that writes, such as a cache's
// writer, and only the batches of the suites the run gives it to hold it.
func TestATrustedRunsBatchMayHoldAWritingSecret(t *testing.T) {
	s, set := fixture(t)
	s.Runs = s.Runs[:2]
	s.Runs[0].Suites[0].Secrets.Batch = map[string]string{"CACHE_WRITER": "cache_writer"}
	s.Runs[0].Suites[2].Secrets.Prepare = map[string]string{"TOKEN": "github_store"}
	set.Secrets.Declare = map[string]map[string]any{"cache_writer": {"from": "sealed", "key": "cache_writer", "writes": true}}
	f, _ := generated(t, s, set)

	main, nightly := f.Pipelines["main"], f.Pipelines["nightly"]

	if got := main.Jobs["go"+batchesSuffix].Steps[1].Secrets; got["CACHE_WRITER"] != "cache_writer" {
		t.Errorf("main's go batch: %v", got)
	}

	if got := main.Jobs["web"+batchesSuffix].Steps[1].Secrets; got["TOKEN"] != "github_store" || got["API_KEY"] != "web_test_key" {
		t.Errorf("main's web batch: %v", got)
	}

	for name, job := range map[string]Job{"main's sandboxes": main.Jobs["sandboxes"+batchesSuffix], "nightly's go": nightly.Jobs["go"+batchesSuffix]} {
		if got := job.Steps[1].Secrets; len(got) > 0 {
			t.Errorf("%s batch holds %v", name, got)
		}
	}

	if !f.Secrets["github_store"].Writes {
		t.Errorf("github_store: %+v", f.Secrets["github_store"])
	}

	if text, err := yaml.Marshal(f.Secrets["cache_writer"]); err != nil || !strings.Contains(string(text), "writes: true") {
		t.Errorf("cache_writer: %s %v", text, err)
	}
}

// A run that may build a proposed change gives its batches no secret that writes, however it writes.
func TestAProposedRunsBatchHoldsNoWritingSecret(t *testing.T) {
	for name, change := range map[string]func(*plugin.Spec, *Settings){
		"a writing token": func(s *plugin.Spec, _ *Settings) {
			s.Runs[2].Suites[0].Secrets.Batch = map[string]string{"TOKEN": "github_store"}
		},
		"a secret declared writing": func(s *plugin.Spec, set *Settings) {
			s.Runs[2].Suites[0].Secrets.Prepare = map[string]string{"CACHE_WRITER": "cache_writer"}
			set.Secrets.Declare = map[string]map[string]any{"cache_writer": {"from": "sealed", "key": "cache_writer", "writes": true}}
		},
	} {
		s, set := fixture(t)
		change(&s, &set)

		if _, _, err := Generate(s, set); !errors.Is(err, ErrSpec) || !strings.Contains(fmt.Sprint(err), "proposed change") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

const registryNode = "shop/node-ci:sha256-1111111111111111111111111111111111111111111111111111111111111111"

// A step whose image is in piperun's registry service runs in the image an image node of the registry
// resolved, and its job waits for that node; the registry's image is left out of images.
func TestAnImageInTheRegistryRunsThroughItsImageNode(t *testing.T) {
	s, set := fixture(t)
	set.Images["node"] = Image{Name: registryNode}
	f, _ := generated(t, s, set)

	if _, ok := f.Images["node"]; ok {
		t.Errorf("images: %v", f.Images)
	}

	for _, pipeline := range []string{"main", "pr"} {
		p := f.Pipelines[pipeline]

		if got := p.Services[serviceRegistry]; got[serviceRegistry] != "registry" {
			t.Errorf("%s: services %v", pipeline, p.Services)
		}

		node := p.Jobs["image_node"]
		if node.Image == nil || *node.Image != (ImageNode{Service: serviceRegistry, Name: registryNode}) || len(node.On) != 1 || len(node.Steps) > 0 {
			t.Errorf("%s: the image node %+v", pipeline, node)
		}

		web := p.Jobs["web"+batchesSuffix]
		if web.Steps[1].Image != "${values.image_node.image}" || !slices.Contains(web.After, After{Job: "image_node"}) {
			t.Errorf("%s: web's batch runs in %s after %v", pipeline, web.Steps[1].Image, web.After)
		}

		if slices.Contains(p.Jobs["go"+batchesSuffix].After, After{Job: "image_node"}) {
			t.Errorf("%s: go's batch waits for the image node", pipeline)
		}
	}

	if _, ok := f.Pipelines["nightly"].Jobs["image_node"]; ok {
		t.Error("nightly, whose steps don't run in it, has the image node")
	}

	// a digest beside the name is the one the node must resolve it to
	set.Images["node"] = Image{Name: registryNode, Digest: "sha256:" + strings.Repeat("1", 64)}
	f, _ = generated(t, s, set)

	if got := f.Pipelines["main"].Jobs["image_node"].Image; got.Digest != "sha256:"+strings.Repeat("1", 64) {
		t.Errorf("the image node's digest: %+v", got)
	}
}

func TestTheRegistrysImagesAreCheckedStrictly(t *testing.T) {
	for name, im := range map[string]Image{
		"a ref beside":        {Name: registryNode, Ref: "node:24"},
		"a credential beside": {Name: registryNode, Credential: "ghcr_read"},
		"no tag":              {Name: "shop/node-ci"},
		"another digest":      {Name: registryNode, Digest: "sha256:" + strings.Repeat("2", 64)},
	} {
		if errs := im.check("node"); len(errs) == 0 {
			t.Errorf("%s: no error", name)
		}
	}

	if errs := (Image{Name: registryNode, Digest: "sha256:" + strings.Repeat("1", 64)}).check("node"); len(errs) > 0 {
		t.Errorf("its own digest: %v", errs)
	}

	_, set := fixture(t)
	set.Images["golang"] = Image{Name: registryNode}

	if err := set.check(); !errors.Is(err, ErrSettings) || !strings.Contains(err.Error(), "planner.pinned") {
		t.Errorf("a planner in the registry: %v", err)
	}
}

const registryPlanner = "shop/shop-ci:sha256-2222222222222222222222222222222222222222222222222222222222222222"

// The plan may run in an image of the registry, unpinned, as a pinned step runs only in an image
// pinned by its digest; pipelinegen's pinned steps run in the planner's pinned image.
func TestThePlanRunsInTheRegistryAndThePinnedStepsInThePinnedImage(t *testing.T) {
	s, set := fixture(t)
	set.Images["ci"] = Image{Name: registryPlanner}
	set.Planner.Image, set.Planner.Pinned = "ci", "golang"
	f, _ := generated(t, s, set)

	for _, pipeline := range []string{"main", "pr"} {
		p := f.Pipelines[pipeline]
		plan := p.Jobs[jobPlan]

		if st := stepNamed(t, plan, "plan"); st.Image != "${values.image_ci.image}" || st.Trust == trustPinned {
			t.Errorf("%s: the plan runs in %s, trust %q", pipeline, st.Image, st.Trust)
		}

		if !slices.Contains(plan.After, After{Job: "image_ci"}) || p.Jobs["image_ci"].Image == nil {
			t.Errorf("%s: the plan waits for %v", pipeline, plan.After)
		}

		for jn, job := range p.Jobs {
			for _, st := range slices.Concat(job.Steps, hookSteps(job.Hooks)) {
				if (st.Trust == trustPinned || job.Trust == trustPinned) && st.Image != "golang" {
					t.Errorf("%s: %s's pinned step %s runs in %s", pipeline, jn, st.Name, st.Image)
				}
			}
		}
	}

	if _, ok := f.Images["golang"]; !ok {
		t.Errorf("images: %v", f.Images)
	}
}

func hookSteps(h *Hooks) []Step {
	if h == nil {
		return nil
	}

	return slices.Concat(h.Failed, h.Stopped, h.Always)
}

// A recording run's batch end observes what the batch left unobserved with the suite's correlators, so
// it runs in the planner's image, fetching them into tools/plugins; one that doesn't record stays a
// pinned step in the pinned image.
func TestARecordingBatchEndRunsInThePlannersImage(t *testing.T) {
	s, set := fixture(t)
	set.Images["ci"] = Image{Name: registryPlanner}
	set.Planner.Image, set.Planner.Pinned = "ci", "golang"
	f, _ := generated(t, s, set)

	web := f.Pipelines["main"].Jobs["web"+batchesSuffix]
	end := web.Hooks.Always[0]

	if end.Image != "${values.image_ci.image}" || end.Trust == trustPinned || !slices.Contains(end.Run, "--tools") {
		t.Errorf("main's web batch end: image %s, trust %q, %v", end.Image, end.Trust, end.Run)
	}

	if !slices.Contains(web.After, After{Job: "image_ci"}) {
		t.Errorf("main's web batches wait for %v", web.After)
	}

	for name, job := range map[string]Job{"pr's go": f.Pipelines["pr"].Jobs["go"+batchesSuffix], "pr's web": f.Pipelines["pr"].Jobs["web"+batchesSuffix]} {
		if end := job.Hooks.Always[0]; end.Image != "golang" || end.Trust != trustPinned || slices.Contains(end.Run, "--tools") {
			t.Errorf("%s batch end: image %s, trust %q, %v", name, end.Image, end.Trust, end.Run)
		}
	}
}

// Without the runner's batches setting a suite's matrix runs the batches the spec says pipelinegen deals
// it, and twice as many where a batch limit may deal more.
func TestTheMatrixRunsTheSpecsBatches(t *testing.T) {
	s, set := fixture(t)
	set.Batches = nil
	s.Suites[0].Parallel, s.Suites[0].Batches = 2, 6
	s.Suites[1].Batches, s.Suites[1].BatchLimit = 3, 60

	f, _ := generated(t, s, set)

	for suite, want := range map[string]int{s.Suites[0].Name: 6, s.Suites[1].Name: 6} {
		if got := len(f.Pipelines["main"].Jobs[suite+batchesSuffix].Matrix[matrixKey]); got != want {
			t.Errorf("%s: a matrix of %d, want %d", suite, got, want)
		}
	}
}

func trainSpec(t *testing.T) (plugin.Spec, Settings) {
	t.Helper()

	s, set := fixture(t)
	s.Tools[0].Version = minTrainTag
	s.Runs = append(s.Runs, plugin.SpecRun{
		Name: "train",
		Trigger: plugin.SpecTrigger{
			Kind: plugin.TriggerTrain, SweepEvery: "2m",
			Train: &plugin.SpecTrain{Run: "main", LandToken: "github_land"},
		},
		Suites: []plugin.SpecRunSuite{{Suite: "go", Minutes: 30, MinutesKey: "suites.go.minutes"}},
	})

	return s, set
}

// A train run is two pipelines: the train's, whose pinned job moves the train every sweep with the
// land token and proposes each candidate to the run's own, which builds it as a proposed change whose
// pipelinegen steps read the candidate's hand-off.
func TestATrainProposesItsCandidatesToItsRun(t *testing.T) {
	s, set := trainSpec(t)
	f, _ := generated(t, s, set)

	tp, ok := f.Pipelines["train"+trainSuffix]
	if !ok {
		t.Fatalf("no train pipeline: %v", slices.Collect(maps.Keys(f.Pipelines)))
	}

	if tick := tp.Triggers[trainTick]; tick.Uses != "cron" || tick.With["schedule"] != "*/2 * * * *" || tick.With["branch"] != "main" || tick.With["always"] != true {
		t.Errorf("the train's tick: %+v", tick)
	}

	move := tp.Jobs[jobTrain]
	if move.Trust != trustPinned || !slices.Equal(move.Proposes, []string{"train"}) || move.Inputs[trainRoot].Artifact != jobSource+"/"+sourceTree {
		t.Errorf("the train job: %+v", move)
	}

	st := move.Steps[0]
	if !slices.Equal(st.Run, []string{tools + toolPipelinegen, "train", "--run", "train", "--root", trainRoot, "--out", trainOut, "--propose", proposeFile}) ||
		st.Outputs[trainOut] != trainOut || st.Secrets[envLandToken] != "github_land" || !f.Secrets["github_land"].Writes {
		t.Errorf("the train step: %+v", st)
	}

	pinned(t, f, "the train", move)

	cand := f.Pipelines["train"]
	labels, _ := cand.Triggers[triggerPull].With["labels"].([]string) //nolint:errcheck // checked by its value

	if trig := cand.Triggers[triggerPull]; trig.Uses != "change" || trig.With["base"] != "main" || trig.With["head"] != candidateHeads ||
		!slices.Equal(labels, []string{proposalLabel}) {
		t.Errorf("the candidates' trigger: %+v", trig)
	}

	plan := cand.Jobs[jobPlan]
	if plan.Inputs[candidateDir].Artifact != candidateFrom || !strings.Contains(plan.Steps[1].Shell, "--trigger "+candidateDir+" --root . ") {
		t.Errorf("the candidate's plan: %+v", plan)
	}

	write := cand.Jobs[jobWrite]
	if write.Inputs[candidateDir].Artifact != candidateFrom {
		t.Errorf("the write job's inputs: %+v", write.Inputs)
	}

	for _, st := range write.Steps {
		if !strings.Contains(strings.Join(st.Run, " "), "--trigger "+candidateDir+" --root "+candidateDir) || slices.Contains(st.Run, "--fetch") {
			t.Errorf("%s: %v", st.Name, st.Run)
		}
	}

	if strings.Contains(cand.Jobs[jobBuild].Steps[1].Shell, "tested") || strings.Contains(cand.Jobs["go"+batchesSuffix].Steps[0].Shell, "tested") {
		t.Error("a candidate, on its branch already, is merged into nothing")
	}

	if cand.Hooks != nil {
		t.Errorf("a stopped hook that can't read the hand-off: %+v", cand.Hooks)
	}
}

func TestATrainNeedsAPipelinegenThatProposes(t *testing.T) {
	s, set := trainSpec(t)
	s.Tools[0].Version = "v0.13.0-rc.42"

	if _, _, err := Generate(s, set); !errors.Is(err, ErrSpec) || !strings.Contains(err.Error(), minTrainTag) {
		t.Fatalf("%v", err)
	}
}

func TestASweepEveryIsACronSchedule(t *testing.T) {
	for every, want := range map[string]string{"": "* * * * *", "1m": "* * * * *", "5m": "*/5 * * * *", "2h": "0 */2 * * *"} {
		if got, err := everyMinutes(every); err != nil || got != want {
			t.Errorf("%q: %q %v", every, got, err)
		}
	}

	for _, bad := range []string{"30s", "7m", "90m", "soon"} {
		if _, err := everyMinutes(bad); err == nil {
			t.Errorf("%q made a schedule", bad)
		}
	}
}
