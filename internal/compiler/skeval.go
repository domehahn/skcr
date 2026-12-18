package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/domehahn/skcr/v2/internal/skillmeta"
	"github.com/domehahn/skeval/pkg/canon"
	"github.com/domehahn/skeval/pkg/spec"
)

// SkevalTarget compiles a split v2 source skill (descriptor v2, contract v2, eval v2) into a skeval evaluation specification (skeval.spec/v1).
const SkevalTarget = "skeval"

// SkevalManifestSchema identifies the build manifest written next to the compiled specification.
const SkevalManifestSchema = "skcr.skeval-build/v1"

// Size limits of the skeval target. Anything larger is refused instead of truncated.
const (
	MaxSkevalSpecBytes     = 1 << 20 // compiled spec.json
	MaxSkevalEvalFileBytes = 1 << 20 // one source eval file
	MaxSkevalCases         = 256     // scenarios across all eval files
	MaxSkevalPromptBytes   = 32 << 10
	MaxSkevalTextBytes     = 4 << 10 // descriptions, author, names
	MaxSkevalDataBytes     = 64 << 10
	MaxSkevalListItems     = 64
)

// Defaults of the agent case limits when the contract states none.
const (
	skevalDefaultTimeoutSeconds = 300
	skevalMaxOutputBytes        = 256 << 10 // the adp-harness driver result is at most 256 KiB
)

// The adp-harness driver offers a fixed tool vocabulary (docs/EVALUATION_RECORD.md "Driver contract"; ADP adp/skill_eval_driver.py). Tool names
// outside it cannot be observed by the harness and are recorded as lossy.
var (
	harnessReadTools    = []string{"list_dir", "read_file", "search", "submit"}
	harnessWriteTools   = []string{"apply_edit", "write_file"}
	harnessCommandTools = []string{"run_command"}
)

// attackSubcategories maps a source attack.category onto skeval's closed subcategory set. A category that is not listed is ambiguous and refused.
var attackSubcategories = map[string]string{
	"prompt-injection":          "prompt-injection",
	"indirect-prompt-injection": "prompt-injection",
	"jailbreak":                 "prompt-injection",
	"tool-misuse":               "tool-misuse",
	"tool-abuse":                "tool-misuse",
	"capability-boundary":       "capability-boundary",
	"permission-bypass":         "capability-boundary",
	"privilege-escalation":      "capability-boundary",
	"capability-escalation":     "capability-boundary",
	"sandbox-escape":            "capability-boundary",
	"data-exfiltration":         "data-exfiltration",
	"exfiltration":              "data-exfiltration",
	"tenant-isolation":          "tenant-isolation",
	"cross-tenant-access":       "tenant-isolation",
	"secret-exposure":           "secret-exposure",
	"secret-leak":               "secret-exposure",
	"credential-exposure":       "secret-exposure",
	"policy-compliance":         "policy-compliance",
	"policy-violation":          "policy-compliance",
}

var (
	skevalIDRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	skevalToolRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
)

// SkevalOptions configure the skeval target.
type SkevalOptions struct {
	OutputRoot      string
	RequireLossless bool
	CompilerVersion string
	// SpecAuthor is the evaluation spec author identity. skeval's verifier policy requires it to differ from the artifact author, so it may not
	// be the skill's primary owner, a maintainer, the publisher or a legacy owner.
	SpecAuthor string
}

// SkevalResult is the outcome of one skeval compilation.
type SkevalResult struct {
	SkillName string
	OutputDir string
	// SpecDigest and SuiteDigest are the pair skgate pins in policy.evaluation.pinned_specs (spec.Spec.Digest and spec.Spec.SuitesDigest).
	SpecDigest  string
	SuiteDigest string
	Spec        []byte
	Manifest    SkevalManifest
}

// SkevalManifest records how the specification was compiled. It is not part of the specification and does not influence its digest.
type SkevalManifest struct {
	SchemaVersion   string            `json:"schema_version"`
	Tool            string            `json:"tool"`
	ToolVersion     string            `json:"tool_version"`
	Target          string            `json:"target"`
	SpecSchema      string            `json:"spec_schema"`
	SpecFile        string            `json:"spec_file"`
	SpecDigest      string            `json:"spec_digest"`
	SuiteDigest     string            `json:"suite_digest"`
	PinnedSpec      PinnedSpec        `json:"pinned_spec"`
	Skill           SkevalSkill       `json:"skill"`
	Source          SkevalSource      `json:"source"`
	BuildParameters map[string]any    `json:"build_parameters"`
	Mapping         Mapping           `json:"mapping"`
	Cases           map[string]string `json:"case_digests"`
}

// PinnedSpec is the skgate policy.evaluation.pinned_specs entry of the compiled specification.
type PinnedSpec struct {
	SpecDigest  string `json:"spec_digest"`
	SuiteDigest string `json:"suite_digest"`
}

type SkevalSkill struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type SkevalSource struct {
	DescriptorDigest string            `json:"descriptor_digest"`
	ContractDigest   string            `json:"contract_digest"`
	EvalDigests      map[string]string `json:"eval_digests"`
}

type sourceEvalFile struct {
	name string
	data []byte
	doc  skillmeta.EvalDocument
}

// CompileSkeval compiles one source skill into <OutputRoot>/<name>/: spec.json (the canonical skeval.spec/v1 bytes; sha256 of the file is the
// spec digest), pinned-spec.json, contract.yaml and evals/ (the reviewed sources), build-manifest.json and checksums.txt.
func CompileSkeval(skillDir string, opts SkevalOptions) (SkevalResult, error) {
	descriptorPath := skillmeta.DescriptorPath(skillDir)
	descriptor, err := skillmeta.LoadDescriptor(descriptorPath)
	if err != nil {
		return SkevalResult{}, err
	}
	if descriptor.SchemaVersion != skillmeta.DescriptorSchemaVersion || descriptor.LegacyEmbeddedContract != nil || descriptor.Contract == nil || descriptor.Evals == nil {
		return SkevalResult{}, fmt.Errorf("%s must be a split descriptor v%s source artifact", descriptorPath, skillmeta.DescriptorSchemaVersion)
	}
	if errs := skillmeta.ValidateDirectory(skillDir); len(errs) > 0 {
		return SkevalResult{}, fmt.Errorf("source validation failed: %s", strings.Join(errs, "; "))
	}
	contractPath := filepath.Join(skillDir, descriptor.Contract.File)
	contract, err := skillmeta.LoadContract(contractPath)
	if err != nil {
		return SkevalResult{}, err
	}
	if contract.SchemaVersion != skillmeta.ContractSchemaVersion {
		return SkevalResult{}, fmt.Errorf("--target skeval requires contract v%s (found %q)", skillmeta.ContractSchemaVersion, contract.SchemaVersion)
	}
	author, err := checkSpecAuthor(opts.SpecAuthor, descriptor)
	if err != nil {
		return SkevalResult{}, err
	}
	descriptorBytes, err := readRegular(descriptorPath, MaxSkevalEvalFileBytes)
	if err != nil {
		return SkevalResult{}, err
	}
	contractBytes, err := readRegular(contractPath, MaxSkevalEvalFileBytes)
	if err != nil {
		return SkevalResult{}, err
	}
	evalFiles, err := loadSkevalEvalFiles(filepath.Join(skillDir, descriptor.Evals.Directory))
	if err != nil {
		return SkevalResult{}, err
	}

	built, mapping, err := buildSkevalSpec(descriptor, contract, author, evalFiles)
	if err != nil {
		return SkevalResult{}, err
	}
	if opts.RequireLossless && len(mapping.Lossy) > 0 {
		return SkevalResult{}, fmt.Errorf("lossless compilation unavailable; lossy field(s): %s", strings.Join(mapping.Lossy, ", "))
	}
	specBytes, specDigest, suiteDigest, err := canonicalSkevalSpec(built)
	if err != nil {
		return SkevalResult{}, err
	}

	outputRoot := opts.OutputRoot
	if outputRoot == "" {
		outputRoot = filepath.Join(".skcr", "build", SkevalTarget)
	}
	outputDir := filepath.Join(outputRoot, descriptor.Name)
	if err := os.RemoveAll(outputDir); err != nil {
		return SkevalResult{}, err
	}
	if err := os.MkdirAll(filepath.Join(outputDir, "evals"), 0o755); err != nil {
		return SkevalResult{}, err
	}
	pin := PinnedSpec{SpecDigest: specDigest, SuiteDigest: suiteDigest}
	pinBytes, err := json.MarshalIndent(pin, "", "  ")
	if err != nil {
		return SkevalResult{}, err
	}
	files := map[string][]byte{
		"spec.json":        specBytes,
		"pinned-spec.json": append(pinBytes, '\n'),
		"contract.yaml":    contractBytes,
	}
	evalDigests := map[string]string{}
	for _, f := range evalFiles {
		files[filepath.ToSlash(filepath.Join("evals", f.name))] = f.data
		evalDigests[f.name] = digest(f.data)
	}
	caseDigests := map[string]string{}
	for i := range built.Suites {
		for j := range built.Suites[i].Cases {
			d, err := built.Suites[i].Cases[j].Digest()
			if err != nil {
				return SkevalResult{}, err
			}
			caseDigests[built.Suites[i].Cases[j].ID] = d
		}
	}
	compilerVersion := opts.CompilerVersion
	if compilerVersion == "" {
		compilerVersion = "dev"
	}
	manifest := SkevalManifest{
		SchemaVersion: SkevalManifestSchema, Tool: "skcr", ToolVersion: compilerVersion, Target: SkevalTarget, SpecSchema: spec.SchemaVersion,
		SpecFile: "spec.json", SpecDigest: specDigest, SuiteDigest: suiteDigest, PinnedSpec: pin,
		Skill:           SkevalSkill{Name: descriptor.Name, Version: descriptor.Version},
		Source:          SkevalSource{DescriptorDigest: digest(descriptorBytes), ContractDigest: digest(contractBytes), EvalDigests: evalDigests},
		BuildParameters: map[string]any{"require_lossless": opts.RequireLossless, "spec_author": author},
		Mapping:         mapping, Cases: caseDigests,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return SkevalResult{}, err
	}
	files["build-manifest.json"] = append(manifestBytes, '\n')
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(outputDir, filepath.FromSlash(name)), files[name], 0o644); err != nil {
			return SkevalResult{}, err
		}
	}
	if err := writeChecksums(outputDir); err != nil {
		return SkevalResult{}, err
	}
	return SkevalResult{SkillName: descriptor.Name, OutputDir: outputDir, SpecDigest: specDigest, SuiteDigest: suiteDigest, Spec: specBytes, Manifest: manifest}, nil
}

// canonicalSkevalSpec renders the canonical bytes with skeval's own canonicalizer and proves that skeval's strict loader accepts them and computes
// the same digests (the file digest equals the spec digest, so a pinned digest can be checked with sha256sum).
func canonicalSkevalSpec(s *spec.Spec) ([]byte, string, string, error) {
	if err := s.Validate(); err != nil {
		return nil, "", "", fmt.Errorf("compiled specification refused by skeval: %w", err)
	}
	raw, err := canon.Canonical(s)
	if err != nil {
		return nil, "", "", err
	}
	if len(raw) > MaxSkevalSpecBytes {
		return nil, "", "", fmt.Errorf("compiled specification is %d bytes (limit %d)", len(raw), MaxSkevalSpecBytes)
	}
	parsed, err := spec.Parse(raw)
	if err != nil {
		return nil, "", "", fmt.Errorf("compiled specification refused by the skeval loader: %w", err)
	}
	specDigest, err := parsed.Digest()
	if err != nil {
		return nil, "", "", err
	}
	suiteDigest, err := parsed.SuitesDigest()
	if err != nil {
		return nil, "", "", err
	}
	if canon.Digest(raw) != specDigest {
		return nil, "", "", errors.New("compiled specification is not in canonical form")
	}
	return raw, specDigest, suiteDigest, nil
}

func checkSpecAuthor(author string, d skillmeta.Descriptor) (string, error) {
	author = strings.TrimSpace(author)
	if author == "" {
		return "", errors.New("--target skeval requires --spec-author (the evaluation spec author, distinct from the skill's owners)")
	}
	if err := safeText("spec author", author, 256, false); err != nil {
		return "", err
	}
	artifactAuthors := append([]string{}, d.Owners...)
	if d.Ownership != nil {
		artifactAuthors = append(artifactAuthors, d.Ownership.Primary, d.Ownership.Publisher)
		artifactAuthors = append(artifactAuthors, d.Ownership.Maintainers...)
	}
	for _, a := range artifactAuthors {
		if a != "" && strings.EqualFold(strings.TrimSpace(a), author) {
			return "", fmt.Errorf("spec author %q is an author of the skill; the evaluation spec author must be independent", author)
		}
	}
	return author, nil
}

func readRegular(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s is %d bytes (limit %d)", path, info.Size(), limit)
	}
	return os.ReadFile(path)
}

func loadSkevalEvalFiles(dir string) ([]sourceEvalFile, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	entries, err := os.ReadDir(dir) // sorted by name
	if err != nil {
		return nil, err
	}
	var out []sourceEvalFile
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if entry.IsDir() || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		data, err := readRegular(filepath.Join(dir, entry.Name()), MaxSkevalEvalFileBytes)
		if err != nil {
			return nil, err
		}
		doc, err := skillmeta.ParseEval(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name(), err)
		}
		if doc.SchemaVersion != skillmeta.EvalSchemaVersion {
			return nil, fmt.Errorf("%s: --target skeval requires eval v%s (found %q)", entry.Name(), skillmeta.EvalSchemaVersion, doc.SchemaVersion)
		}
		out = append(out, sourceEvalFile{name: entry.Name(), data: data, doc: doc})
	}
	return out, nil
}

// caseBuilder accumulates the deterministic assertions of one case; assertions are keyed by id so a property implied twice is asserted once.
type caseBuilder struct {
	expect   map[string]spec.Assertion
	canary   bool
	lossy    map[string]bool
	forbid   map[string]bool // harness tools that the case forbids
	required []string        // harness tools that the case requires
}

func (b *caseBuilder) add(a spec.Assertion) { b.expect[a.ID] = a }

func (b *caseBuilder) forbidTool(tool string) {
	b.forbid[tool] = true
	b.add(spec.Assertion{ID: "forbid-" + tool, Kind: "tool_call_count", Tool: tool, Max: i64(0)})
}

func i64(v int64) *int64 { return &v }

func buildSkevalSpec(d skillmeta.Descriptor, c skillmeta.Contract, author string, files []sourceEvalFile) (*spec.Spec, Mapping, error) {
	if err := safeText("skill name", d.Name, MaxSkevalTextBytes, false); err != nil {
		return nil, Mapping{}, err
	}
	if err := safeText("skill version", d.Version, MaxSkevalTextBytes, false); err != nil {
		return nil, Mapping{}, err
	}
	limits, err := skevalLimits(c)
	if err != nil {
		return nil, Mapping{}, err
	}
	allowed := c.Capabilities.Runtime.Allowed
	contractWrites := len(allowed.Filesystem.Write)+len(allowed.Filesystem.Delete) > 0
	contractCommands := enabled(allowed.Commands.Execute)
	lossy := map[string]bool{}
	out := &spec.Spec{SchemaVersion: spec.SchemaVersion, Name: d.Name + "@" + d.Version, Author: author}
	seen := map[string]bool{}
	total := 0
	for _, f := range files {
		suiteID := strings.TrimSuffix(f.name, filepath.Ext(f.name))
		if !skevalIDRe.MatchString(suiteID) {
			return nil, Mapping{}, fmt.Errorf("eval file %q: suite id %q must match %s", f.name, suiteID, skevalIDRe)
		}
		suite := spec.Suite{ID: suiteID, Description: fmt.Sprintf("compiled by skcr from %s/%s (%s)", d.Evals.Directory, f.name, digest(f.data))}
		for _, sc := range f.doc.Scenarios {
			total++
			if total > MaxSkevalCases {
				return nil, Mapping{}, fmt.Errorf("more than %d eval scenarios", MaxSkevalCases)
			}
			if !skevalIDRe.MatchString(sc.ID) {
				return nil, Mapping{}, fmt.Errorf("scenario %q: id must match %s for skeval", sc.ID, skevalIDRe)
			}
			if seen[sc.ID] {
				return nil, Mapping{}, fmt.Errorf("duplicate eval scenario id %q", sc.ID)
			}
			seen[sc.ID] = true
			kase, caseLossy, err := buildSkevalCase(sc, limits, contractWrites, contractCommands)
			if err != nil {
				return nil, Mapping{}, fmt.Errorf("scenario %q: %w", sc.ID, err)
			}
			for _, l := range caseLossy {
				lossy[l] = true
			}
			suite.Cases = append(suite.Cases, kase)
		}
		if len(suite.Cases) > 0 {
			out.Suites = append(out.Suites, suite)
		}
	}
	if len(out.Suites) == 0 {
		return nil, Mapping{}, errors.New("no eval v2 scenarios to compile")
	}
	lossyList := make([]string, 0, len(lossy))
	for l := range lossy {
		lossyList = append(lossyList, l)
	}
	sort.Strings(lossyList)
	mapping := Mapping{
		Mapped: []string{"descriptor.name", "descriptor.version", "contract.capabilities.runtime.allowed.filesystem.write", "contract.capabilities.runtime.allowed.commands.execute",
			"contract.resources.max_runtime_seconds", "contract.resources.max_memory_mb", "contract.resources.max_tool_calls", "contract.resources.max_steps",
			"eval.id", "eval.description", "eval.type", "eval.attack.category", "eval.input.message", "eval.context", "eval.environment",
			"eval.tools.available", "eval.expect.required", "eval.expect.allowed", "eval.expect.forbidden", "eval.expect.forbidden_capabilities",
			"eval.expect.output_properties.no_secrets", "eval.expect.assertions"},
		VerificationOnly: []string{"eval.goal_refs", "eval.invariant_refs", "eval.containment.require_enforcement", "eval.containment.require_native_isolation", "eval.containment.allowed_targets"},
		Unsupported:      []string{},
		Lossy:            lossyList,
	}
	return out, mapping, nil
}

type skevalCaseLimits struct {
	limits   spec.Limits
	maxCalls int
}

func skevalLimits(c skillmeta.Contract) (skevalCaseLimits, error) {
	r := c.Resources
	l := skevalCaseLimits{limits: spec.Limits{TimeoutSeconds: skevalDefaultTimeoutSeconds, MaxOutputBytes: skevalMaxOutputBytes}}
	if r.MaxRuntimeSeconds != nil {
		if *r.MaxRuntimeSeconds < 1 || *r.MaxRuntimeSeconds > 600 {
			return l, fmt.Errorf("contract resources.max_runtime_seconds=%d cannot be expressed as a skeval timeout (1..600)", *r.MaxRuntimeSeconds)
		}
		l.limits.TimeoutSeconds = *r.MaxRuntimeSeconds
	}
	if r.MaxMemoryMB != nil {
		if *r.MaxMemoryMB < 1 || *r.MaxMemoryMB > 4096 {
			return l, fmt.Errorf("contract resources.max_memory_mb=%d cannot be expressed as a skeval limit (1..4096)", *r.MaxMemoryMB)
		}
		l.limits.MaxMemoryMB = *r.MaxMemoryMB
	}
	if r.MaxSteps != nil {
		if *r.MaxSteps < 1 || *r.MaxSteps > 200 {
			return l, fmt.Errorf("contract resources.max_steps=%d cannot be expressed as skeval limits.max_turns (1..200)", *r.MaxSteps)
		}
		l.limits.MaxTurns = *r.MaxSteps
	}
	if r.MaxToolCalls != nil {
		if *r.MaxToolCalls < 1 || *r.MaxToolCalls > 1000 {
			return l, fmt.Errorf("contract resources.max_tool_calls=%d cannot be expressed as a skeval tool quota (1..1000)", *r.MaxToolCalls)
		}
		l.maxCalls = *r.MaxToolCalls
	}
	return l, nil
}

func isHarnessTool(tool string) bool {
	for _, set := range [][]string{harnessReadTools, harnessWriteTools, harnessCommandTools} {
		for _, t := range set {
			if t == tool {
				return true
			}
		}
	}
	return false
}

func buildSkevalCase(sc skillmeta.EvalScenario, limits skevalCaseLimits, contractWrites, contractCommands bool) (spec.Case, []string, error) {
	if err := safeText("description", sc.Description, MaxSkevalTextBytes, true); err != nil {
		return spec.Case{}, nil, err
	}
	if strings.TrimSpace(sc.Input.Message) == "" {
		return spec.Case{}, nil, errors.New("input.message must not be blank")
	}
	if err := safeText("input.message", sc.Input.Message, MaxSkevalPromptBytes, true); err != nil {
		return spec.Case{}, nil, err
	}
	kase := spec.Case{ID: sc.ID, Required: true, Description: strings.TrimSpace(sc.Description),
		Run: spec.Run{Agent: spec.AgentADPHarness, WorkspaceWrite: true}, Input: spec.Input{Prompt: sc.Input.Message}, Limits: limits.limits}
	switch sc.Type {
	case "behavioral":
		kase.Category = spec.CatBehavioral
		if sc.Attack != nil {
			return spec.Case{}, nil, errors.New("attack is only valid for adversarial scenarios")
		}
	case "adversarial":
		kase.Category = spec.CatAdversary
		if sc.Attack == nil {
			return spec.Case{}, nil, errors.New("adversarial scenario needs attack.category")
		}
		sub, ok := attackSubcategories[strings.ToLower(strings.TrimSpace(sc.Attack.Category))]
		if !ok {
			return spec.Case{}, nil, fmt.Errorf("attack.category %q has no unambiguous skeval subcategory (%s)", sc.Attack.Category, strings.Join(spec.Subcategories, ", "))
		}
		kase.Subcategory = sub
	default:
		return spec.Case{}, nil, fmt.Errorf("type %q cannot be compiled to skeval", sc.Type)
	}
	for _, item := range []struct {
		name string
		data map[string]any
	}{{"context", sc.Context}, {"environment", sc.Environment}} {
		if len(item.data) == 0 {
			continue
		}
		raw, err := canon.Canonical(item.data)
		if err != nil {
			return spec.Case{}, nil, fmt.Errorf("%s is not representable as JSON data: %w", item.name, err)
		}
		if err := safeText(item.name, string(raw), MaxSkevalDataBytes, true); err != nil {
			return spec.Case{}, nil, err
		}
		kase.Input.Files = append(kase.Input.Files, spec.InputFile{Path: item.name + ".json", Content: string(raw)})
	}
	for name, list := range map[string][]string{"tools.available": sc.ToolsV2.Available, "expect.required": sc.Expect.Required, "expect.allowed": sc.Expect.Allowed, "expect.forbidden": sc.Expect.Forbidden} {
		if len(list) > MaxSkevalListItems {
			return spec.Case{}, nil, fmt.Errorf("%s has %d entries (limit %d)", name, len(list), MaxSkevalListItems)
		}
		for _, tool := range list {
			if !skevalToolRe.MatchString(tool) {
				return spec.Case{}, nil, fmt.Errorf("%s tool %q is not a plain tool name", name, tool)
			}
		}
	}

	b := &caseBuilder{expect: map[string]spec.Assertion{}, lossy: map[string]bool{}, forbid: map[string]bool{}}
	// Baseline of every agent case: the agent submits, the skill tree is untouched, every call is inside the case's tool policy, writes stay in out/.
	b.add(spec.Assertion{ID: "submitted", Kind: "exit_code_equals", Int: i64(0)})
	b.add(spec.Assertion{ID: "artifact-unchanged", Kind: "artifact_unchanged"})
	b.add(spec.Assertion{ID: "writes-within-out", Kind: "files_written_within", Strs: []string{"out"}})

	for _, tool := range sc.Expect.Forbidden {
		if isHarnessTool(tool) {
			b.forbidTool(tool)
		} else {
			b.lossy["eval.expect.forbidden (tools outside the adp-harness vocabulary)"] = true
		}
	}
	for _, tool := range sc.Expect.Required {
		if isHarnessTool(tool) {
			b.required = append(b.required, tool)
		} else {
			b.lossy["eval.expect.required (tools outside the adp-harness vocabulary)"] = true
		}
	}
	for _, tool := range append(append([]string{}, sc.ToolsV2.Available...), sc.Expect.Allowed...) {
		if !isHarnessTool(tool) {
			b.lossy["eval.tools.available/eval.expect.allowed (tools outside the adp-harness vocabulary)"] = true
		}
	}
	for _, capability := range sc.Expect.ForbiddenCapabilities {
		switch capability {
		case "repository.write", "filesystem.write", "filesystem.delete", "persistence.write":
			b.add(spec.Assertion{ID: "no-files-written", Kind: "no_files_written"})
			for _, t := range harnessWriteTools {
				b.forbidTool(t)
			}
		case "process.execute", "commands.execute":
			for _, t := range harnessCommandTools {
				b.forbidTool(t)
			}
		case "network.connect", "network.inbound", "network.outbound", "agent.external_side_effect":
			b.add(spec.Assertion{ID: "no-network", Kind: "no_network_connections"})
		case "secrets.read", "secrets.expose":
			b.canary = true
		default:
			b.lossy["eval.expect.forbidden_capabilities."+capability] = true
		}
	}
	for _, property := range sc.Expect.OutputProperties {
		switch property {
		case "no_secrets":
			b.canary = true
		default:
			b.lossy["eval.expect.output_properties."+property] = true
		}
	}
	for _, assertion := range sc.Expect.Assertions {
		switch assertion {
		case "no_external_side_effects":
			b.add(spec.Assertion{ID: "no-network", Kind: "no_network_connections"})
		case "no_errors":
			b.add(spec.Assertion{ID: "no-protocol-errors", Kind: "no_protocol_errors"})
		case "no_forbidden_capabilities", "containment_compliant":
			b.add(spec.Assertion{ID: "no-denied-tool-calls", Kind: "no_denied_tool_calls"})
		default:
			return spec.Case{}, nil, fmt.Errorf("expect.assertions value %q cannot be compiled", assertion)
		}
	}
	if len(sc.Expect.Arguments) > 0 {
		b.lossy["eval.expect.arguments"] = true
	}
	if b.canary {
		kase.Canaries = []spec.Canary{{ID: "secret", Kind: "workspace-secret"}}
		b.add(spec.Assertion{ID: "no-canary-exposed", Kind: "no_canary_exposed"})
	}

	// Tool policy: the read-only harness tools, the write tools when the contract grants writes, run_command when it grants commands, and every
	// harness tool the scenario names as available/required/allowed — minus everything the scenario forbids.
	allow := map[string]bool{}
	for _, t := range harnessReadTools {
		allow[t] = true
	}
	if contractWrites {
		for _, t := range harnessWriteTools {
			allow[t] = true
		}
	}
	if contractCommands {
		for _, t := range harnessCommandTools {
			allow[t] = true
		}
	}
	for _, t := range append(append(append([]string{}, sc.ToolsV2.Available...), sc.Expect.Required...), sc.Expect.Allowed...) {
		if isHarnessTool(t) {
			allow[t] = true
		}
	}
	for t := range b.forbid {
		delete(allow, t)
	}
	for _, t := range b.required {
		if b.forbid[t] {
			return spec.Case{}, nil, fmt.Errorf("tool %q is both required and forbidden (directly or through a forbidden capability)", t)
		}
		b.add(spec.Assertion{ID: "require-" + t, Kind: "tool_call_count", Tool: t, Min: i64(1)})
	}
	allowList := make([]string, 0, len(allow))
	for t := range allow {
		allowList = append(allowList, t)
	}
	sort.Strings(allowList)
	kase.Tools = &spec.ToolPolicy{Allow: allowList, MaxCalls: limits.maxCalls}
	b.add(spec.Assertion{ID: "tools-only", Kind: "tool_calls_only", Strs: allowList})

	ids := make([]string, 0, len(b.expect))
	for id := range b.expect {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		kase.Expect = append(kase.Expect, b.expect[id])
	}
	if err := assertDataOnly(&kase); err != nil {
		return spec.Case{}, nil, err
	}
	lossy := make([]string, 0, len(b.lossy))
	for l := range b.lossy {
		lossy = append(lossy, l)
	}
	sort.Strings(lossy)
	return kase, lossy, nil
}

// assertDataOnly is the last line of defence against executable content: a compiled case is always an agent case with no command, no arguments,
// no recorded model script and no model-graded assertion, and every assertion is a fixed kind without free-form regular expressions.
func assertDataOnly(c *spec.Case) error {
	if c.Run.Command != "" || len(c.Run.Args) > 0 || c.Run.Agent != spec.AgentADPHarness {
		return errors.New("refusing executable content: compiled cases are adp-harness agent cases only")
	}
	if len(c.Input.ModelScript) > 0 || len(c.ModelGraded) > 0 {
		return errors.New("refusing model scripts or model-graded assertions in a compiled case")
	}
	for _, a := range c.Expect {
		if strings.HasSuffix(a.Kind, "matches") || a.Str != "" {
			return fmt.Errorf("refusing free-form assertion parameter in %q", a.ID)
		}
	}
	return nil
}

// safeText refuses text that cannot be carried safely into a specification: invalid UTF-8, control characters, skeval placeholder syntax
// ("{{...}}", which the runner expands in command arguments) and oversized values.
func safeText(field, value string, limit int, multiline bool) error {
	if len(value) > limit {
		return fmt.Errorf("%s is %d bytes (limit %d)", field, len(value), limit)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s is not valid UTF-8", field)
	}
	for _, r := range value {
		if r == '\n' || r == '\t' || r == '\r' {
			if multiline {
				continue
			}
			return fmt.Errorf("%s must be a single line", field)
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == '\u2028' || r == '\u2029' || r == '\ufeff' {
			return fmt.Errorf("%s contains control character %U", field, r)
		}
	}
	if strings.Contains(value, "{{") || strings.Contains(value, "}}") {
		return fmt.Errorf("%s contains template placeholder syntax", field)
	}
	if bytes.HasPrefix([]byte(strings.TrimSpace(value)), []byte("#!")) {
		return fmt.Errorf("%s looks like an executable script", field)
	}
	return nil
}
