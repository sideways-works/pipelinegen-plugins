package generate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// ErrSettings is a runner config this runner can't write a pipeline from.
var ErrSettings = errors.New("piperun-runner config")

// Settings are the runner's config block, its plugin entry's config: what piperun.yaml needs that
// pipelinegen.yaml doesn't say.
type Settings struct {
	// Resource is the repository's git resource, which the triggers watch and `uses: git` checks out.
	Resource Resource `json:"resource"`
	// Images are the images steps run in, by the name a suite's image and the program give: each a
	// reference and its digest.
	Images map[string]Image `json:"images"`
	// Program is the repository's CI program, built once a build and run by every batch.
	Program Program `json:"program"`
	// Planner is where pipelinegen's own steps run: the plan, each suite's dealing, the batches' ends
	// and each suite's end. Left out, the program's image and needs rule.
	Planner Planner `json:"planner"`
	// Secrets says where the secrets come from, by piperun's backend (sealed, env or file); each
	// secret's key is its var's name in pipelinegen.yaml. A secret in Secrets.Declare is declared
	// as written there instead.
	Secrets Secrets `json:"secrets"`
	// Needs are piperun's `needs` rules, by suite; "default" for every suite without one.
	Needs map[string]string `json:"needs"`
	// Devices are the devices a suite's step opens without privilege, by suite: /dev/kvm,
	// /dev/fuse or /dev/net/tun.
	Devices map[string][]string `json:"devices"`
	// Batches are how many batches a suite's matrix runs, by suite, 1 to 64, where pipelinegen may deal
	// it more than its parallel (its batches, batch_minutes or batch_limit): pipelinegen deals the
	// suite at most that many, and a batch it didn't deal ends at once.
	Batches map[string]int `json:"batches"`
	// Include is a piperun.yaml fragment of the repository's, relative to its root, merged into the
	// file.
	Include string `json:"include"`
	// Pipelines names the pipeline a run writes, by run, where it isn't the run's own name: runs of
	// one config share a namespace, and a repository built by two runners may want the same
	// pipeline names on both.
	Pipelines map[string]string `json:"pipelines"`
	// Registry is the registry service's instance the images given by name are pulled through;
	// "registry" when left out.
	Registry string `json:"registry"`
	// Integration is the key of the integration that imported the repository, such as github: a pull
	// request's run then starts on the integration's pr event, as piperun takes changes there, rather
	// than on the change trigger.
	Integration string `json:"integration"`
}

type Resource struct {
	Name   string `json:"name"`
	Remote string `json:"remote"`
	// Credential is the secret piperun clones with, a token for reading; none for a public
	// repository.
	Credential string `json:"credential"`
}

type Image struct {
	Ref    string `json:"ref"    yaml:"ref"`
	Digest string `json:"digest" yaml:"digest"`
	// Credential is the secret piperun pulls the image with from a private registry.
	Credential string `json:"credential,omitempty" yaml:"credential,omitempty"`
	// Name, in place of Ref, is the image's name in piperun's registry service, such as
	// shop/shop-ci:sha256-<hex>: a step runs in it through an image node of the registry.
	Name string `json:"name,omitempty" yaml:"-"`
}

// inRegistry is whether the image is pulled through the registry service's image node.
func (i Image) inRegistry() bool { return i.Name != "" }

// Program is the CI program: a Bazel target that the ci-build job builds with Bazelisk and hands
// to the suites' batches, each of which runs `<program> batch <suite> /ci` on the batch pipelinegen
// dealt it.
type Program struct {
	// Target is the program's Bazel label, such as //ci.
	Target string `json:"target"`
	// Image names one of Images: the one the program is built in.
	Image string `json:"image"`
	// Needs is the build's needs rule.
	Needs string `json:"needs"`
	// Minutes is the build's time limit; the plan's limit when left out.
	Minutes int `json:"minutes"`
	// Bazelisk pins the Bazelisk the program is built and the plan runs Bazel with, in place of the
	// spec's.
	Bazelisk *Bazelisk `json:"bazelisk"`
}

// Planner is the images and needs rule of pipelinegen's own steps.
type Planner struct {
	// Image names one of Images: the one the plan runs in, which may be the registry's.
	Image string `json:"image"`
	// Pinned names one of Images, pinned by its ref and digest: the one pipelinegen's pinned steps run
	// in (the dealing, a pull request's write, the batches' and suites' ends, the stopped hook).
	// Image when left out.
	Pinned string `json:"pinned"`
	Needs  string `json:"needs"`
}

// Bazelisk is a release of Bazelisk and the sha256 of its linux-amd64 binary.
type Bazelisk struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

type Secrets struct {
	From string `json:"from"`
	// Declare are piperun declarations of secrets by their var's name, written into the file as
	// they are, for a secret no backend of From holds, such as a token piperun mints per build.
	Declare map[string]map[string]any `json:"declare"`
}

// declaredWrites says whether a declared secret writes, as piperun reads it: by its writes key,
// else, for a minted GitHub token, by any permission beyond read, or none given, which is all of
// the app's.
func declaredWrites(d map[string]any) bool {
	if w, ok := d["writes"].(bool); ok {
		return w
	}

	if d["from"] != "github-app" {
		return false
	}

	perms, ok := d["permissions"].(map[string]any)
	if !ok || len(perms) == 0 {
		return true
	}

	for _, level := range perms {
		if level != "read" {
			return true
		}
	}

	return false
}

var (
	name    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	digest  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	sha256  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	version = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	// label is a Bazel target in the main repository, which the build's shell names unquoted.
	// registryName is an image in the registry service: its repository path and a tag.
	registryName = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	label        = regexp.MustCompile(`^//[A-Za-z0-9_./-]*(:[A-Za-z0-9_.+-]+)?$`)
	// backends are piperun's secret backends.
	backends = []string{"sealed", "env", "file"}
	// devices are those a piperun step may open without privilege.
	devices = []string{"/dev/kvm", "/dev/fuse", "/dev/net/tun"}
)

// ReadSettings reads the config block strictly: a key it doesn't know is an error, since a setting
// it ignored would leave the pipeline other than meant.
func ReadSettings(config map[string]any) (Settings, error) {
	var s Settings

	data, err := json.Marshal(config)
	if err != nil {
		return s, fmt.Errorf("%w: %w", ErrSettings, err)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&s); err != nil {
		return s, fmt.Errorf("%w: %w", ErrSettings, err)
	}

	if s.Resource.Name == "" {
		s.Resource.Name = "source"
	}

	if s.Planner.Image == "" {
		s.Planner.Image = s.Program.Image
	}

	if s.Planner.Pinned == "" {
		s.Planner.Pinned = s.Planner.Image
	}

	if s.Planner.Needs == "" {
		s.Planner.Needs = s.Program.Needs
	}

	if s.Secrets.From == "" {
		s.Secrets.From = "sealed"
	}

	if s.Registry == "" {
		s.Registry = "registry"
	}

	return s, s.check()
}

func (s Settings) check() error {
	var errs []error

	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s", ErrSettings, fmt.Sprintf(format, args...)))
	}

	if !name.MatchString(s.Resource.Name) {
		bad("resource.name %q is no piperun name", s.Resource.Name)
	}

	if s.Resource.Remote == "" {
		bad("resource.remote: the repository's clone URL is required")
	}

	if s.Resource.Credential != "" && !name.MatchString(s.Resource.Credential) {
		bad("resource.credential %q is no piperun name", s.Resource.Credential)
	}

	for _, n := range sortedKeys(s.Images) {
		errs = append(errs, s.Images[n].check(n)...)
	}

	if s.Images[s.Planner.Pinned].inRegistry() {
		bad("planner.pinned %q is in the registry: pipelinegen's pinned steps run only in an image pinned by its ref and digest; give planner.pinned one", s.Planner.Pinned)
	}

	if _, ok := s.Images[s.Planner.Pinned]; !ok {
		bad("planner.pinned %q names none of images", s.Planner.Pinned)
	}

	if !name.MatchString(s.Registry) {
		bad("registry %q is no piperun name", s.Registry)
	}

	errs = append(errs, s.Program.check(s.Images)...)

	if _, ok := s.Images[s.Planner.Image]; !ok && s.Planner.Image != s.Program.Image {
		bad("planner.image %q names none of images", s.Planner.Image)
	}

	if !slices.Contains(backends, s.Secrets.From) {
		bad("secrets.from %q: sealed, env or file", s.Secrets.From)
	}

	for _, n := range sortedKeys(s.Secrets.Declare) {
		if from, ok := s.Secrets.Declare[n]["from"].(string); !ok || from == "" || !name.MatchString(n) {
			bad("secrets.declare.%s needs a piperun name and a from", n)
		}
	}

	errs = append(errs, s.checkSuites()...)

	if s.Integration != "" && !name.MatchString(s.Integration) {
		bad("integration %q is no piperun name", s.Integration)
	}

	for _, run := range sortedKeys(s.Pipelines) {
		if !name.MatchString(s.Pipelines[run]) {
			bad("pipelines.%s %q is no piperun name", run, s.Pipelines[run])
		}
	}

	if s.Include != "" && (path.IsAbs(s.Include) || path.Clean(s.Include) != s.Include || strings.HasPrefix(s.Include, "../")) {
		bad("include %q: a clean path inside the repository, relative to its root", s.Include)
	}

	return errors.Join(errs...)
}

// check checks an image entry: a ref and its digest, with a credential for a private registry, or a
// name in piperun's registry service, whose tag may be its digest.
func (i Image) check(n string) []error {
	var errs []error

	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s", ErrSettings, fmt.Sprintf(format, args...)))
	}

	switch {
	case !name.MatchString(n):
		bad("images.%s: %q is no piperun name", n, n)
	case i.inRegistry():
		if i.Ref != "" || i.Credential != "" || !registryName.MatchString(i.Name) || i.Digest != "" && !digest.MatchString(i.Digest) {
			bad("images.%s: a name in the registry, such as shop/shop-ci:sha256-<hex>, and no ref or credential", n)
		}

		if tag, ok := strings.CutPrefix(i.Name[strings.LastIndex(i.Name, ":")+1:], "sha256-"); ok && i.Digest != "" && i.Digest != "sha256:"+tag {
			bad("images.%s: name %s names another digest than %s", n, i.Name, i.Digest)
		}
	case i.Ref == "" || !digest.MatchString(i.Digest):
		bad("images.%s needs a ref and a sha256: digest, or a name in the registry", n)
	case i.Credential != "" && !name.MatchString(i.Credential):
		bad("images.%s.credential %q is no piperun name", n, i.Credential)
	}

	return errs
}

// checkSuites checks the settings given per suite: its devices and its batches.
func (s Settings) checkSuites() []error {
	var errs []error

	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s", ErrSettings, fmt.Sprintf(format, args...)))
	}

	for _, suite := range sortedKeys(s.Devices) {
		for _, d := range s.Devices[suite] {
			if !slices.Contains(devices, d) {
				bad("devices.%s: %q is none of %s", suite, d, strings.Join(devices, ", "))
			}
		}
	}

	for _, suite := range sortedKeys(s.Batches) {
		if n := s.Batches[suite]; n < 1 || n > maxMatrix {
			bad("batches.%s %d: piperun runs a matrix of 1 to %d batches", suite, n, maxMatrix)
		}
	}

	return errs
}

func (p Program) check(images map[string]Image) []error {
	var errs []error

	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s", ErrSettings, fmt.Sprintf(format, args...)))
	}

	if !label.MatchString(p.Target) {
		bad("program.target %q: the CI program's Bazel label, such as //ci", p.Target)
	}

	if _, ok := images[p.Image]; !ok {
		bad("program.image %q names none of images", p.Image)
	}

	if p.Minutes < 0 {
		bad("program.minutes %d: a time limit in minutes", p.Minutes)
	}

	if b := p.Bazelisk; b != nil && (!version.MatchString(b.Version) || !sha256.MatchString(b.SHA256)) {
		bad("program.bazelisk: its version, such as v1.30.0, and the sha256 of its linux-amd64 binary")
	}

	return errs
}

// needs is the suite's needs rule, else the default one.
func (s Settings) needs(suite string) string {
	if n, ok := s.Needs[suite]; ok {
		return n
	}

	return s.Needs["default"]
}
