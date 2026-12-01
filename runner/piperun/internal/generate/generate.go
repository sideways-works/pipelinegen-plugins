// Package generate writes piperun's piperun.yaml, format 2, for a pipelinegen config: one pipeline per
// run, whose ci-build job builds the repository's CI program once and whose job per suite runs that
// program in as many batches as the suite's parallel.
package generate

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/sideways-works/pipelinegen/plugin"
)

// ErrSpec is a config this runner can't run on piperun.
var ErrSpec = errors.New("piperun-runner")

// The job that builds the CI program, its output and the directory the output is in, which every
// suite's job takes as its input of the same name.
const (
	jobBuild   = "ci-build"
	outProgram = "ci"
	dirProgram = "ci-bin"
	program    = "./" + dirProgram + "/" + outProgram
)

// The program's task directory in a step, and its cache inside it: a cache per image for the
// batches, Bazel's own for ci-build alone. Each stays on the worker that filled it rather than going
// to the blob store, as build caches are large and cheap to fill again where they are missing.
const (
	taskDir    = "/ci"
	cacheDir   = taskDir + "/cache"
	cacheBazel = "ci-bazel"
	cacheImage = "ci-"
)

// The batches: a suite runs in as many as its parallel, four when it gives none; piperun runs a
// matrix of at most 64.
const (
	matrixKey       = "batch"
	defaultParallel = 4
	maxMatrix       = 64
)

// The environment of a batch's step: its suite and how many batches the suite has.
const (
	envSuite   = "SUITE"
	envBatches = "BATCHES"
)

const (
	toolBazelisk = "bazelisk"
	bazeliskRepo = "bazelbuild/bazelisk"
)

// batchShell runs the step's share of its suite: the batch the matrix gives it, the only one
// without a matrix.
const batchShell = program + ` batch "$SUITE" ` + taskDir + ` --of "$BATCHES" --index "${PIPERUN_MATRIX_BATCH:-1}"` + "\n"

// noSelection is said of every pipeline: the batches deal the whole suite themselves.
const noSelection = "piperun runs every slice of each suite, dealt into its batches by the CI program: " +
	"pipelinegen's selection, statuses and records don't run on piperun yet"

// Generate is the piperun.yaml of the spec with the runner's settings, and the notices of what a
// person should know of it.
func Generate(s plugin.Spec, set Settings) (File, []string, error) {
	g := &gen{s: s, set: set, secrets: map[string]Secret{}, caches: map[string]Cache{}}

	tool, err := g.bazelisk()
	if err != nil {
		return File{}, nil, err
	}

	suites := map[string]plugin.SpecSuite{}
	for _, su := range s.Suites {
		suites[su.Name] = su
	}

	var errs []error

	for _, suite := range sortedKeys(set.Devices) {
		if _, ok := suites[suite]; !ok {
			errs = append(errs, fmt.Errorf("%w: devices.%s names no suite of the config", ErrSpec, suite))
		}
	}

	f := File{
		Version:   2,
		Images:    map[string]Image{},
		Tools:     map[string]Tool{toolBazelisk: tool},
		Resources: map[string]Res{set.Resource.Name: g.resource()},
		Pipelines: map[string]Pipeline{},
	}

	for _, r := range s.Runs {
		p, err := g.pipeline(r, suites)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		f.Pipelines[r.Name] = p
	}

	if err := errors.Join(errs...); err != nil {
		return File{}, nil, err
	}

	for _, n := range g.images {
		f.Images[n] = set.Images[n]
	}

	if len(g.caches) > 0 {
		f.Caches = g.caches
	}

	if len(g.secrets) > 0 {
		f.Secrets = g.secrets
	}

	return f, []string{noSelection}, nil
}

type gen struct {
	s       plugin.Spec
	set     Settings
	secrets map[string]Secret
	caches  map[string]Cache
	images  []string
}

// bazelisk is the Bazelisk the program is built with: the config's pin, else the spec's. piperun
// fetches a tool by URL and checks it by the sha256 of what the URL serves, the linux-amd64 binary.
func (g *gen) bazelisk() (Tool, error) {
	at := func(repo, v, sum string) Tool {
		return Tool{URL: "https://github.com/" + repo + "/releases/download/" + v + "/bazelisk-linux-amd64", SHA256: sum}
	}

	if b := g.set.Program.Bazelisk; b != nil {
		return at(bazeliskRepo, b.Version, b.SHA256), nil
	}

	for _, t := range g.s.Tools {
		if t.Name != plugin.ToolBazelisk {
			continue
		}

		if !version.MatchString(t.Version) || !sha256.MatchString(t.SHA256) {
			return Tool{}, fmt.Errorf("%w: piperun fetches Bazelisk by its binary's sha256: pin it in the runner config's program.bazelisk, its version and the sha256 of bazelisk-linux-amd64", ErrSpec)
		}

		return at(cmp.Or(t.Repository, bazeliskRepo), t.Version, t.SHA256), nil
	}

	return Tool{}, fmt.Errorf("%w: no Bazelisk to build the CI program with: pin it in the runner config's program.bazelisk", ErrSpec)
}

func (g *gen) resource() Res {
	with := map[string]any{"remote": g.set.Resource.Remote}
	if c := g.set.Resource.Credential; c != "" {
		with["credential"] = c
		g.secret(c)
	}

	return Res{Uses: "git", With: with}
}

// secret declares a secret by its var's name. None of the runner's writes: every step it writes runs
// the commit's code.
func (g *gen) secret(name string) {
	g.secrets[name] = Secret{From: g.set.Secrets.From, Key: name}
}

func (g *gen) image(name string) error {
	if _, ok := g.set.Images[name]; !ok {
		return fmt.Errorf("%w: image %q is none of the runner config's images", ErrSpec, name)
	}

	if !slices.Contains(g.images, name) {
		g.images = append(g.images, name)
		slices.Sort(g.images)
	}

	return nil
}

// cache declares a cache that stays on its worker.
func (g *gen) cache(name string) {
	kept := false
	g.caches[name] = Cache{Shared: &kept}
}

func (g *gen) pipeline(r plugin.SpecRun, suites map[string]plugin.SpecSuite) (Pipeline, error) {
	trigName, trig, err := g.trigger(r)
	if err != nil {
		return Pipeline{}, err
	}

	if trigName == jobBuild {
		return Pipeline{}, fmt.Errorf("%w: run %s: its trigger would take the name of the pipeline's %s job", ErrSpec, r.Name, jobBuild)
	}

	build, err := g.build(trigName)
	if err != nil {
		return Pipeline{}, err
	}

	p := Pipeline{Triggers: map[string]Trigger{trigName: trig}, Jobs: map[string]Job{jobBuild: build}}

	var errs []error

	for _, rs := range r.Suites {
		su, ok := suites[rs.Suite]
		if !ok {
			errs = append(errs, fmt.Errorf("%w: run %s: no suite %s in the spec", ErrSpec, r.Name, rs.Suite))

			continue
		}

		if _, taken := p.Jobs[su.Name]; taken || su.Name == trigName {
			errs = append(errs, fmt.Errorf("%w: run %s: suite %s's job would take the name of the pipeline's %s", ErrSpec, r.Name, su.Name, su.Name))

			continue
		}

		job, err := g.suite(r, rs, su, trigName)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		p.Jobs[su.Name] = job
	}

	if err := errors.Join(errs...); err != nil {
		return Pipeline{}, err
	}

	return p, nil
}

// build is the ci-build job: the CI program built once a build with the pinned Bazelisk, in Bazel's
// own cache, and handed on as an artifact, which reaches a batch on any worker in any image.
func (g *gen) build(trigger string) (Job, error) {
	pr := g.set.Program
	if err := g.image(pr.Image); err != nil {
		return Job{}, fmt.Errorf("program: %w", err)
	}

	minutes := cmp.Or(pr.Minutes, g.s.Limits.Plan)
	if minutes <= 0 {
		return Job{}, fmt.Errorf("%w: %s has no time limit: set the runner config's program.minutes", ErrSpec, jobBuild)
	}

	g.cache(cacheBazel)

	shell := strings.Join([]string{
		"export BAZELISK_HOME=" + cacheDir + "/bazelisk",
		`bazel() { /piperun/tools/` + toolBazelisk + ` --output_user_root=` + cacheDir + `/bazel "$@"; }`,
		"trap 'bazel shutdown' EXIT",
		"bazel build " + pr.Target,
		"mkdir -p " + dirProgram,
		`cp -L "$(bazel info execution_root)/$(bazel cquery --output=files ` + pr.Target + `)" ` + dirProgram + "/" + outProgram,
	}, "\n") + "\n"

	return Job{
		On: []string{trigger}, Needs: pr.Needs, Timeout: duration(minutes),
		Steps: []Step{
			{Uses: "git"},
			{
				Name: "build " + pr.Target, Image: pr.Image,
				Caches:  map[string]string{cacheBazel: cacheDir},
				Tools:   []string{toolBazelisk},
				Outputs: map[string]string{outProgram: dirProgram},
				Shell:   shell,
			},
		},
	}, nil
}

// trigger is the run's trigger in piperun's words, by the name its jobs start on: push for a
// branch, the run's own name for a timer, manual by hand. A pull request's or a forge's run can't
// run on piperun yet.
func (g *gen) trigger(r plugin.SpecRun) (string, Trigger, error) {
	t := r.Trigger
	res := g.set.Resource.Name

	switch t.Kind {
	case "branch":
		return "push", Trigger{Uses: "git", With: map[string]any{"resource": res, "branch": t.Branch}}, nil
	case plugin.TriggerContinuous:
		return "push", Trigger{Uses: "git", With: map[string]any{"resource": res, "branch": t.Branch, "mode": "continuous"}}, nil
	case "timer":
		trig, err := g.cron(r)

		return r.Name, trig, err
	case "manual":
		trig := Trigger{Uses: "manual"}
		if t.Branch != "" {
			trig.With = map[string]any{"branch": t.Branch}
		}

		return "manual", trig, nil
	}

	return "", Trigger{}, fmt.Errorf("%w: run %s: a %s trigger can't run on piperun yet", ErrSpec, r.Name, t.Kind)
}

// cron is a timer run's trigger: its start each day it names, late by up to its window; piperun
// builds a commit only once, as a timer run that skips an unchanged commit does.
func (g *gen) cron(r plugin.SpecRun) (Trigger, error) {
	tm := r.Trigger.Timer
	if tm == nil {
		return Trigger{}, fmt.Errorf("%w: run %s: a timer without its times", ErrSpec, r.Name)
	}

	start, err := clock(tm.Start)
	if err != nil {
		return Trigger{}, fmt.Errorf("%w: run %s: start: %w", ErrSpec, r.Name, err)
	}

	stop, err := clock(tm.Stop)
	if err != nil {
		return Trigger{}, fmt.Errorf("%w: run %s: stop: %w", ErrSpec, r.Name, err)
	}

	window := (stop - start + 24*60) % (24 * 60)
	if window == 0 {
		window = 24 * 60
	}

	days := "*"
	if len(tm.Days) > 0 {
		days = strings.ToLower(strings.Join(tm.Days, ","))
	}

	with := map[string]any{
		"schedule": fmt.Sprintf("%d %d * * %s", start%60, start/60, days),
		"window":   strconv.Itoa(window) + "m",
		"branch":   r.Trigger.Branch,
	}

	if tm.Location != "" {
		with["location"] = tm.Location
	}

	return Trigger{Uses: "cron", With: with}, nil
}

// clock reads "H:MM" as minutes since midnight.
func clock(s string) (int, error) {
	h, m, ok := strings.Cut(s, ":")

	hh, errH := strconv.Atoi(h)
	mm, errM := strconv.Atoi(m)

	if !ok || errH != nil || errM != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, fmt.Errorf("%w: %q is no H:MM", ErrSpec, s)
	}

	return hh*60 + mm, nil
}

// suite is the suite's job, named after the suite: once ci-build passed, a matrix of its batches,
// each a step that prepares and runs its share of the suite through the CI program. Each piperun
// step is a container of its own, with only the work directory and the caches kept between steps,
// so the prepare and the slices run in one.
func (g *gen) suite(r plugin.SpecRun, rs plugin.SpecRunSuite, su plugin.SpecSuite, trigger string) (Job, error) {
	where := "run " + r.Name + ", suite " + su.Name

	switch {
	case su.Steps == nil:
		return Job{}, fmt.Errorf("%w: %s runs a Concourse task file (run_slice); on piperun give the suite steps, which the CI program runs", ErrSpec, where)
	case len(su.WholeSuite) > 0:
		return Job{}, fmt.Errorf("%w: %s: its whole-suite checks are Concourse tasks, which piperun can't run yet", ErrSpec, where)
	case su.Image == "":
		return Job{}, fmt.Errorf("%w: %s has no image", ErrSpec, where)
	case su.Steps.PrepareImage != "" && su.Steps.PrepareImage != su.Image:
		return Job{}, fmt.Errorf("%w: %s prepares in image %s and runs its slices in %s; on piperun a batch prepares and runs in one step's container, so in one image", ErrSpec, where, su.Steps.PrepareImage, su.Image)
	case rs.Minutes <= 0:
		return Job{}, fmt.Errorf("%w: %s has no time limit", ErrSpec, where)
	}

	if err := g.image(su.Image); err != nil {
		return Job{}, fmt.Errorf("%s: %w", where, err)
	}

	batches := cmp.Or(su.Parallel, defaultParallel)
	if batches < 1 || batches > maxMatrix {
		return Job{}, fmt.Errorf("%w: %s: parallel %d; piperun runs a matrix of 1 to %d batches", ErrSpec, where, batches, maxMatrix)
	}

	env := map[string]string{}

	for k, v := range rs.Params {
		if k == envSuite || k == envBatches {
			return Job{}, fmt.Errorf("%w: %s: param %s is the runner's own, set for the CI program", ErrSpec, where, k)
		}

		// {cache} is the batch's cache, as pipelinegen's drivers read it
		env[k] = strings.ReplaceAll(v, "{cache}", cacheDir)
	}

	env[envSuite] = su.Name
	env[envBatches] = strconv.Itoa(batches)

	secrets, err := g.stepSecrets(rs)
	if err != nil {
		return Job{}, fmt.Errorf("%s: %w", where, err)
	}

	cache := cacheImage + su.Image
	if !name.MatchString(cache) {
		return Job{}, fmt.Errorf("%w: %s: its cache's name %s is too long for piperun", ErrSpec, where, cache)
	}

	g.cache(cache)

	job := Job{
		On: []string{trigger}, After: []string{jobBuild}, Needs: g.set.needs(su.Name),
		Inputs:  map[string]Input{dirProgram: {Artifact: jobBuild + "/" + outProgram}},
		Timeout: duration(rs.Minutes),
		Steps: []Step{
			{Uses: "git"},
			{
				Name: su.Name, Image: su.Image, Env: env, Secrets: secrets,
				Caches: map[string]string{cache: cacheDir},
				// a suite that runs containers of its own nests them, never privileged
				Nested:  su.Privileged,
				Devices: g.set.Devices[su.Name],
				Shell:   batchShell,
			},
		},
	}

	if batches > 1 {
		job.Matrix = map[string][]string{matrixKey: {}}
		for i := 1; i <= batches; i++ {
			job.Matrix[matrixKey] = append(job.Matrix[matrixKey], strconv.Itoa(i))
		}
	}

	return job, nil
}

// stepSecrets are the secrets of the suite's prepare and its batches, which share one step: a
// variable both name must be filled by the same var.
func (g *gen) stepSecrets(rs plugin.SpecRunSuite) (map[string]string, error) {
	out := map[string]string{}

	for _, kind := range []map[string]string{rs.Secrets.Prepare, rs.Secrets.Batch} {
		for env, v := range kind {
			if have, ok := out[env]; ok && have != v {
				return nil, fmt.Errorf("%w: secret %s is %s for the prepare and %s for the batches, which run in one step", ErrSpec, env, have, v)
			}

			out[env] = v
		}
	}

	for _, v := range out {
		g.secret(v)
	}

	return out, nil
}

// duration is a time limit in piperun's words: whole hours as hours, else minutes.
func duration(minutes int) string {
	if minutes%60 == 0 {
		return strconv.Itoa(minutes/60) + "h"
	}

	return strconv.Itoa(minutes) + "m"
}

func sortedKeys[V any](m map[string]V) []string {
	out := slices.Collect(maps.Keys(m))
	slices.Sort(out)

	return out
}
