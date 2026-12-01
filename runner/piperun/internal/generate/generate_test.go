package generate

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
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

	for name, text := range map[string][]byte{"merged": merged, "alone": alone} {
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

// A suite's job carries the suite's name, fans out to one matrix value per batch (the suite's
// parallel, else 4, and no matrix for one), and its step reads the suite and the batch count.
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
			job, ok := p.Jobs[rs.Suite]
			if !ok {
				t.Errorf("%s: no job %s", r.Name, rs.Suite)

				continue
			}

			n := cmp.Or(parallel[rs.Suite], defaultParallel)

			var want []string
			for i := 1; i <= n && n > 1; i++ {
				want = append(want, strconv.Itoa(i))
			}

			if !slices.Equal(job.Matrix[matrixKey], want) || (n == 1) != (job.Matrix == nil) {
				t.Errorf("%s/%s: matrix %v, want batches %v", r.Name, rs.Suite, job.Matrix, want)
			}

			st := job.Steps[len(job.Steps)-1]
			if st.Env[envSuite] != rs.Suite || st.Env[envBatches] != strconv.Itoa(n) {
				t.Errorf("%s/%s: env %v", r.Name, rs.Suite, st.Env)
			}

			if !strings.Contains(st.Shell, `--of "$BATCHES" --index "${PIPERUN_MATRIX_BATCH:-1}"`) {
				t.Errorf("%s/%s: the step doesn't run its share: %s", r.Name, rs.Suite, st.Shell)
			}
		}
	}
}

// The program is built by ci-build alone, in Bazel's cache, and reaches the suites as ci-build's
// output; a suite's job waits for ci-build and its step mounts no tool and calls no Bazel.
func TestBatchesRunTheProgramBuiltOnce(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	if c, ok := f.Caches[cacheBazel]; !ok || c.Shared == nil || *c.Shared {
		t.Errorf("caches.%s: Bazel's cache is declared and kept on its worker", cacheBazel)
	}

	for pname, p := range f.Pipelines {
		build, ok := p.Jobs[jobBuild]
		if !ok {
			t.Fatalf("%s: no %s", pname, jobBuild)
		}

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
			if jname == jobBuild {
				continue
			}

			if !slices.Contains(job.After, jobBuild) || job.Inputs[dirProgram].Artifact != jobBuild+"/"+outProgram {
				t.Errorf("%s/%s: after %v, inputs %v", pname, jname, job.After, job.Inputs)
			}

			for _, st := range job.Steps {
				if _, ok := st.Caches[cacheBazel]; ok || len(st.Tools) > 0 || strings.Contains(st.Shell, "bazel") {
					t.Errorf("%s/%s runs Bazel: %+v", pname, jname, st)
				}

				if st.Uses == "" && !strings.HasPrefix(st.Shell, "./ci-bin/ci batch ") {
					t.Errorf("%s/%s doesn't run the program: %s", pname, jname, st.Shell)
				}
			}
		}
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
		st := main.Jobs[suite].Steps[1]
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

	if got := f.Pipelines["main"].Jobs["go"].Steps[1].Env["BAZELISK_HOME"]; got != "/ci/cache/bazelisk" {
		t.Fatalf("go's BAZELISK_HOME %q: {cache} is the batch's cache", got)
	}

	if got := f.Pipelines["main"].Jobs["sandboxes"].Timeout; got != "4h" {
		t.Fatalf("sandboxes timeout %q", got)
	}

	if got := f.Pipelines["main"].Jobs["web"].Timeout; got != "45m" {
		t.Fatalf("web timeout %q", got)
	}
}

// No step the runner writes holds a secret that writes: every one runs the commit's code.
func TestNoStepHoldsAWritingSecret(t *testing.T) {
	s, set := fixture(t)
	f, _ := generated(t, s, set)

	for n, sec := range f.Secrets {
		if sec.Writes || sec.Key != n || sec.From != "sealed" {
			t.Errorf("secret %s: %+v", n, sec)
		}
	}

	if got := f.Pipelines["main"].Jobs["web"].Steps[1].Secrets; got["API_KEY"] != "web_test_key" || len(got) != 1 {
		t.Errorf("web's secrets %v", got)
	}
}

func TestWhatPiperunCantRunIsRefusedByName(t *testing.T) {
	for name, change := range map[string]func(*plugin.Spec, *Settings){
		"a task file suite": func(s *plugin.Spec, _ *Settings) { s.Suites[0].Steps = nil; s.Suites[0].RunSlice = "ci/go.yml" },
		"a pull request run": func(s *plugin.Spec, _ *Settings) {
			s.Runs[0].Trigger = plugin.SpecTrigger{Kind: plugin.TriggerPullRequests, Base: "main"}
		},
		"an unknown image": func(s *plugin.Spec, _ *Settings) { s.Suites[0].Image = "rust" },
		"a whole-suite check": func(s *plugin.Spec, _ *Settings) {
			s.Suites[0].WholeSuite = []plugin.SpecWholeSuite{{Name: "cover", Task: "ci/cover.yml"}}
		},
		"a prepare in another image": func(s *plugin.Spec, _ *Settings) { s.Suites[2].Steps.PrepareImage = "golang" },
		"more batches than a matrix": func(s *plugin.Spec, _ *Settings) { s.Suites[0].Parallel = maxMatrix + 1 },
		"a param the runner sets":    func(s *plugin.Spec, _ *Settings) { s.Runs[0].Suites[0].Params = map[string]string{envBatches: "9"} },
		"no time limit":              func(s *plugin.Spec, _ *Settings) { s.Runs[0].Suites[0].Minutes = 0 },
		"no bazelisk":                func(s *plugin.Spec, _ *Settings) { s.Tools = s.Tools[:1] },
		"bazelisk by sums alone": func(s *plugin.Spec, _ *Settings) {
			s.Tools[1].SHA256, s.Tools[1].Sums = "", strings.Repeat("a", 64)
		},
		"a device for no suite": func(_ *plugin.Spec, set *Settings) { set.Devices = map[string][]string{"rust": {"/dev/kvm"}} },
		"a suite named as the trigger": func(s *plugin.Spec, _ *Settings) {
			s.Suites[0].Name, s.Runs[0].Suites[0].Suite, s.Runs[1].Suites[0].Suite = "push", "push", "push"
		},
		"prepare and batch secrets apart": func(s *plugin.Spec, _ *Settings) {
			s.Runs[0].Suites[2].Secrets.Prepare = map[string]string{"API_KEY": "other"}
		},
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
		"a key gone":         func(c map[string]any) { c["planner"] = map[string]any{"image": "g"} },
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
	if !ok || !slices.Equal(deploy.After, []string{"go", "web"}) || !got.Secrets["deploy_hook"].Writes {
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

	if _, err := Text(f, []byte("pipelines:\n  main:\n    jobs:\n      go: {timeout: 30m}\n")); err != nil {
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
