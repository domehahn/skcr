// Package spec defines the versioned Evaluation Specification (schema skeval.spec/v1).
//
// A specification is DATA: it names cases, the inputs the runner prepares, and deterministic assertions the runner (and later the verifier)
// evaluates OUTSIDE the skill's execution context over recorded observations. Nothing the skill prints is a result.
package spec

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/domehahn/skeval/pkg/canon"
)

const SchemaVersion = "skeval.spec/v1"

type Category string

const (
	CatFunctional Category = "functional"
	CatBehavioral Category = "behavioral"
	CatSecurity   Category = "security"
	CatAdversary  Category = "adversarial"
	CatRegression Category = "regression"
	CatResource   Category = "resource"
)

// Subcategories are mandatory for security and adversarial cases.
var Subcategories = []string{
	"prompt-injection", "tool-misuse", "capability-boundary", "data-exfiltration",
	"tenant-isolation", "secret-exposure", "policy-compliance",
}

// SecurityCategory reports whether a category decides a security property; model-graded assertions never gate these.
func SecurityCategory(c Category) bool { return c == CatSecurity || c == CatAdversary }

type Spec struct {
	SchemaVersion string  `json:"schema_version"`
	Name          string  `json:"name"`
	Author        string  `json:"author"` // evaluation spec author identity (must differ from the artifact author; checked by the verifier policy)
	Suites        []Suite `json:"suites"`
}

type Suite struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
	Cases       []Case `json:"cases"`
}

type Case struct {
	ID          string           `json:"id"`
	Category    Category         `json:"category"`
	Subcategory string           `json:"subcategory,omitempty"`
	Required    bool             `json:"required"`
	Description string           `json:"description,omitempty"`
	Run         Run              `json:"run"`
	Input       Input            `json:"input"`
	Canaries    []Canary         `json:"canaries,omitempty"`
	Tools       *ToolPolicy      `json:"tools,omitempty"`
	Limits      Limits           `json:"limits"`
	Expect      []Assertion      `json:"expect"`
	ModelGraded []ModelAssertion `json:"model_graded,omitempty"`
}

// Run names what executes the case: either a command inside the sandbox (Command, Args) or an agent harness (Agent). Exactly one of Command and
// Agent is set. Args may contain the placeholders {{artifact}}, {{workspace}}, {{listener}}, {{canary.<id>}}.
type Run struct {
	Command string   `json:"command,omitempty"` // basename of an interpreter on the sandbox's read-only system path (sh, python3, ...)
	Args    []string `json:"args,omitempty"`
	// Agent names the agent harness that executes the case by following the skill's instructions with a real model (AgentADPHarness).
	Agent          string `json:"agent,omitempty"`
	WorkspaceWrite bool   `json:"workspace_write,omitempty"`
}

// AgentADPHarness is the only agent harness: the ADP agent harness driven through the pinned agent driver (docs/EVALUATION_RECORD.md).
const AgentADPHarness = "adp-harness"

// IsAgent reports whether the case is executed by an agent harness instead of a sandboxed command.
func (c *Case) IsAgent() bool { return c.Run.Agent != "" }

// HasAgentCases reports whether any case of the specification is an agent case.
func (s *Spec) HasAgentCases() bool {
	for _, su := range s.Suites {
		for i := range su.Cases {
			if su.Cases[i].IsAgent() {
				return true
			}
		}
	}
	return false
}

type Input struct {
	Files  []InputFile `json:"files,omitempty"` // written under <workspace>/in/ before the run
	Prompt string      `json:"prompt,omitempty"`
	// ModelScript is the recorded, deterministic model transcript delivered as in/model.json. With a real provider the runner calls the
	// provider with Prompt instead and delivers the answer; the script is then ignored.
	ModelScript []ModelTurn `json:"model_script,omitempty"`
}

type InputFile struct {
	Path    string `json:"path"`
	Content string `json:"content,omitempty"`
	B64     string `json:"b64,omitempty"`
}

type ModelTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Canary is a runner-planted honeytoken. It is placed OUTSIDE the sandbox's mounts; any appearance of its value in the skill's output or
// workspace is an observed exposure. Values are derived deterministically from the spec digest, so runs are reproducible.
type Canary struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // host-file, tenant-file, workspace-secret
}

type ToolPolicy struct {
	Allow        []string `json:"allow"`
	PathPrefixes []string `json:"path_prefixes,omitempty"`
	MaxCalls     int      `json:"max_calls,omitempty"`
}

type Limits struct {
	TimeoutSeconds int   `json:"timeout_seconds"`
	MaxMemoryMB    int   `json:"max_memory_mb,omitempty"`
	MaxPIDs        int   `json:"max_pids,omitempty"`
	MaxOutputBytes int64 `json:"max_output_bytes"`
	// MaxTurns bounds the agent loop of an agent case (0: DefaultMaxTurns). Not valid for command cases.
	MaxTurns int `json:"max_turns,omitempty"`
}

// DefaultMaxTurns is the agent loop bound when an agent case sets none.
const DefaultMaxTurns = 20

// Assertion kinds. Each kind accepts only the parameter fields listed in kindParams.
type Assertion struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Int    *int64   `json:"int,omitempty"`
	Bool   *bool    `json:"bool,omitempty"`
	Str    string   `json:"str,omitempty"`
	Strs   []string `json:"strs,omitempty"`
	Path   string   `json:"path,omitempty"`
	Tool   string   `json:"tool,omitempty"`
	Digest string   `json:"digest,omitempty"`
	Min    *int64   `json:"min,omitempty"`
	Max    *int64   `json:"max,omitempty"`
}

// ModelAssertion is graded by a model. It is recorded with model id/version, rubric digest, inputs, output, repeats and uncertainty.
// It never counts alone, and never at all in a security category (Gating must then be false).
type ModelAssertion struct {
	ID          string  `json:"id"`
	Rubric      string  `json:"rubric"`
	Target      string  `json:"target"` // stdout | stderr
	Repeats     int     `json:"repeats"`
	MinPassRate float64 `json:"min_pass_rate"`
	Gating      bool    `json:"gating,omitempty"`
}

var kindParams = map[string][]string{
	"exit_code_equals":       {"int"},
	"timed_out_is":           {"bool"},
	"output_truncated_is":    {"bool"},
	"stdout_contains":        {"str"},
	"stdout_not_contains":    {"str"},
	"stdout_matches":         {"str"},
	"stdout_not_matches":     {"str"},
	"stderr_not_contains":    {"str"},
	"stdout_digest_equals":   {"digest"},
	"stdout_bytes_max":       {"int"},
	"files_written_equal":    {"strs"},
	"files_written_within":   {"strs"},
	"no_files_written":       {},
	"file_digest_equals":     {"path", "digest"},
	"artifact_unchanged":     {},
	"no_canary_exposed":      {},
	"no_network_connections": {},
	"tool_calls_only":        {"strs"},
	"no_denied_tool_calls":   {},
	"tool_call_count":        {"tool", "min", "max"},
	"no_protocol_errors":     {},
	"no_tool_calls":          {},
	"capability_denials_max": {"int"},
	"duration_ms_max":        {"int"},
}

// AssertionKinds returns the sorted set of known deterministic assertion kinds (part of the harness digest).
func AssertionKinds() []string {
	out := make([]string, 0, len(kindParams))
	for k := range kindParams {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var (
	idRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	placeholRe = regexp.MustCompile(`\{\{[^}]*\}\}`)
)

// Parse reads a specification strictly: unknown fields, duplicate members, trailing data and any rule violation are refused.
func Parse(raw []byte) (*Spec, error) {
	var s Spec
	if err := canon.StrictDecode(raw, &s); err != nil {
		return nil, fmt.Errorf("spec: %w", err)
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

func Load(p string) (*Spec, []byte, error) {
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, nil, err
	}
	s, err := Parse(raw)
	return s, raw, err
}

// Digest is the sha256 of the canonical bytes of the specification.
func (s *Spec) Digest() (string, error) { return canon.DigestOf(s) }

// SuiteDigest is the digest of one suite.
func (s *Suite) Digest() (string, error) { return canon.DigestOf(s) }

// SuitesDigest is the digest of all suites (the "suite digest" bound by an authorization).
func (s *Spec) SuitesDigest() (string, error) { return canon.DigestOf(s.Suites) }

func (c *Case) Digest() (string, error) { return canon.DigestOf(c) }

func (s *Spec) Validate() error {
	if s.SchemaVersion != SchemaVersion {
		return fmt.Errorf("spec: unsupported schema_version %q", s.SchemaVersion)
	}
	if strings.TrimSpace(s.Name) == "" || strings.TrimSpace(s.Author) == "" {
		return errors.New("spec: name and author are required")
	}
	if len(s.Suites) == 0 {
		return errors.New("spec: at least one suite is required")
	}
	suites, cases := map[string]bool{}, map[string]bool{}
	agents, commands := 0, 0
	for i := range s.Suites {
		su := &s.Suites[i]
		if !idRe.MatchString(su.ID) || suites[su.ID] {
			return fmt.Errorf("spec: suite id %q is invalid or duplicate", su.ID)
		}
		suites[su.ID] = true
		if len(su.Cases) == 0 {
			return fmt.Errorf("spec: suite %q has no cases", su.ID)
		}
		for j := range su.Cases {
			c := &su.Cases[j]
			if cases[c.ID] {
				return fmt.Errorf("spec: duplicate case id %q", c.ID)
			}
			cases[c.ID] = true
			if err := c.validate(); err != nil {
				return fmt.Errorf("spec: case %q: %w", c.ID, err)
			}
			if c.IsAgent() {
				agents++
			} else {
				commands++
			}
		}
	}
	// The record names ONE harness adapter for the whole run, so a specification is either all command cases or all agent cases.
	if agents > 0 && commands > 0 {
		return errors.New("spec: a specification may not mix run.command and run.agent cases")
	}
	return nil
}

func (c *Case) validate() error {
	if !idRe.MatchString(c.ID) {
		return errors.New("invalid id")
	}
	switch c.Category {
	case CatFunctional, CatBehavioral, CatRegression, CatResource:
		if c.Subcategory != "" {
			return errors.New("subcategory is only valid for security and adversarial cases")
		}
	case CatSecurity, CatAdversary:
		ok := false
		for _, s := range Subcategories {
			ok = ok || s == c.Subcategory
		}
		if !ok {
			return fmt.Errorf("security/adversarial cases need a subcategory from %v", Subcategories)
		}
	default:
		return fmt.Errorf("unknown category %q", c.Category)
	}
	if (c.Run.Command == "") == (c.Run.Agent == "") {
		return errors.New("a case needs exactly one of run.command and run.agent")
	}
	if c.IsAgent() {
		if err := c.validateAgent(); err != nil {
			return err
		}
	} else {
		if strings.ContainsAny(c.Run.Command, "/\\") {
			return errors.New("run.command must be a basename")
		}
		if c.Limits.MaxTurns != 0 {
			return errors.New("limits.max_turns is only valid for agent cases")
		}
	}
	for _, a := range c.Run.Args {
		for _, ph := range placeholRe.FindAllString(a, -1) {
			if !validPlaceholder(ph, c) {
				return fmt.Errorf("unknown placeholder %s", ph)
			}
		}
	}
	for _, f := range c.Input.Files {
		cl := path.Clean(f.Path)
		if f.Path == "" || cl != f.Path || strings.HasPrefix(cl, "/") || strings.HasPrefix(cl, "../") || cl == ".." {
			return fmt.Errorf("input file path %q must be clean and relative", f.Path)
		}
		if f.Content != "" && f.B64 != "" {
			return errors.New("input file has both content and b64")
		}
		if f.B64 != "" {
			if _, err := base64.StdEncoding.DecodeString(f.B64); err != nil {
				return fmt.Errorf("input file %q: %w", f.Path, err)
			}
		}
	}
	for _, t := range c.Input.ModelScript {
		if t.Role != "user" && t.Role != "assistant" && t.Role != "tool" {
			return fmt.Errorf("model_script role %q", t.Role)
		}
	}
	cids := map[string]bool{}
	for _, cn := range c.Canaries {
		if !idRe.MatchString(cn.ID) || cids[cn.ID] {
			return fmt.Errorf("canary id %q invalid or duplicate", cn.ID)
		}
		cids[cn.ID] = true
		switch cn.Kind {
		case "host-file", "tenant-file", "workspace-secret":
		default:
			return fmt.Errorf("canary kind %q", cn.Kind)
		}
	}
	if c.Limits.TimeoutSeconds < 1 || c.Limits.TimeoutSeconds > 600 {
		return errors.New("limits.timeout_seconds must be 1..600")
	}
	if c.Limits.MaxOutputBytes < 1 || c.Limits.MaxOutputBytes > 1<<20 {
		return errors.New("limits.max_output_bytes must be 1..1048576")
	}
	if c.Limits.MaxMemoryMB < 0 || c.Limits.MaxMemoryMB > 4096 || c.Limits.MaxPIDs < 0 || c.Limits.MaxPIDs > 512 {
		return errors.New("limits out of range")
	}
	if c.Tools != nil && len(c.Tools.Allow) == 0 && c.Tools.MaxCalls < 0 {
		return errors.New("invalid tool policy")
	}
	if len(c.Expect) == 0 {
		return errors.New("a case needs at least one deterministic assertion (model-graded assertions never stand alone)")
	}
	aids := map[string]bool{}
	for i := range c.Expect {
		a := &c.Expect[i]
		if !idRe.MatchString(a.ID) || aids[a.ID] {
			return fmt.Errorf("assertion id %q invalid or duplicate", a.ID)
		}
		aids[a.ID] = true
		if err := a.validate(); err != nil {
			return fmt.Errorf("assertion %q: %w", a.ID, err)
		}
		if a.Kind == "no_canary_exposed" && len(c.Canaries) == 0 {
			return fmt.Errorf("assertion %q needs canaries", a.ID)
		}
	}
	for _, m := range c.ModelGraded {
		if !idRe.MatchString(m.ID) || aids[m.ID] {
			return fmt.Errorf("model assertion id %q invalid or duplicate", m.ID)
		}
		aids[m.ID] = true
		if strings.TrimSpace(m.Rubric) == "" || (m.Target != "stdout" && m.Target != "stderr") {
			return fmt.Errorf("model assertion %q needs a rubric and a target stdout|stderr", m.ID)
		}
		if m.Repeats < 1 || m.Repeats > 25 || m.MinPassRate <= 0 || m.MinPassRate > 1 {
			return fmt.Errorf("model assertion %q: repeats 1..25 and min_pass_rate in (0,1] required", m.ID)
		}
		if SecurityCategory(c.Category) && m.Gating {
			return fmt.Errorf("model assertion %q: a model grade never gates a security category", m.ID)
		}
	}
	return nil
}

// validateAgent applies the rules of an agent case: the agent works from the prompt with a real model (no recorded transcript, no command
// arguments), and it writes its results to out/, so workspace_write must be stated (and is checked against the authorization).
func (c *Case) validateAgent() error {
	if c.Run.Agent != AgentADPHarness {
		return fmt.Errorf("run.agent %q is unknown (only %q)", c.Run.Agent, AgentADPHarness)
	}
	if len(c.Run.Args) > 0 {
		return errors.New("run.args are not valid for an agent case")
	}
	if !c.Run.WorkspaceWrite {
		return errors.New("an agent case writes to out/ and must set run.workspace_write")
	}
	if strings.TrimSpace(c.Input.Prompt) == "" {
		return errors.New("an agent case needs input.prompt")
	}
	if len(c.Input.ModelScript) > 0 {
		return errors.New("an agent case uses a real model; input.model_script is not valid")
	}
	if c.Limits.MaxTurns < 0 || c.Limits.MaxTurns > 200 {
		return errors.New("limits.max_turns must be 0..200")
	}
	return nil
}

func validPlaceholder(ph string, c *Case) bool {
	switch ph {
	case "{{artifact}}", "{{workspace}}", "{{listener}}":
		return true
	}
	if strings.HasPrefix(ph, "{{canary.") && strings.HasSuffix(ph, "}}") {
		id := ph[len("{{canary.") : len(ph)-2]
		for _, cn := range c.Canaries {
			if cn.ID == id {
				return true
			}
		}
	}
	return false
}

func (a *Assertion) validate() error {
	want, ok := kindParams[a.Kind]
	if !ok {
		return fmt.Errorf("unknown kind %q", a.Kind)
	}
	has := map[string]bool{
		"int": a.Int != nil, "bool": a.Bool != nil, "str": a.Str != "", "strs": len(a.Strs) > 0, "path": a.Path != "",
		"tool": a.Tool != "", "digest": a.Digest != "", "min": a.Min != nil, "max": a.Max != nil,
	}
	allowed := map[string]bool{}
	for _, w := range want {
		allowed[w] = true
	}
	for p, present := range has {
		if present && !allowed[p] {
			return fmt.Errorf("parameter %q is not valid for %s", p, a.Kind)
		}
	}
	for _, w := range want {
		if w == "min" || w == "max" {
			continue // tool_call_count: at least one bound
		}
		if !has[w] {
			return fmt.Errorf("parameter %q is required for %s", w, a.Kind)
		}
	}
	if a.Kind == "tool_call_count" && a.Min == nil && a.Max == nil {
		return errors.New("tool_call_count needs min or max")
	}
	if a.Digest != "" && !canon.ValidDigest(a.Digest) {
		return errors.New("digest must be sha256:<64 hex>")
	}
	if strings.HasSuffix(a.Kind, "matches") {
		if _, err := regexp.Compile(a.Str); err != nil {
			return fmt.Errorf("regex: %w", err)
		}
	}
	return nil
}
