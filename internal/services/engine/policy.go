// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// PolicyVersion is the only engine policy format version accepted.
const PolicyVersion = "ztd-engine-policy-v1"

// MaxPolicyBytes bounds a policy file read from disk.
const MaxPolicyBytes = 1 << 20

// disallowedSchemaKeywords are JSON Schema keywords that could circumvent
// additionalProperties: false or bypass grammar/Go argument validation.
var disallowedSchemaKeywords = []string{
	"$ref",
	"anyOf",
	"oneOf",
	"allOf",
	"not",
	"patternProperties",
	"dependencies",
	"dependentSchemas",
	"if",
	"then",
	"else",
}

// Policy is the static tool policy the engine compiles into the sampler's
// grammar. Anything a grammar can express lives here: which tools exist and
// what shape their arguments take. A tool the policy does not list is removed
// from the request before the chat template renders, so the model is neither
// told about it nor able to produce it.
//
// Rules a grammar cannot express (substring denials, data-flow taint, and the
// CEL governance bundle) are enforced while decoding and at emission; see Guard.
type Policy struct {
	Version string                `yaml:"version" json:"version"`
	Tools   map[string]ToolPolicy `yaml:"tools" json:"tools"`
	// DenyPatterns are RE2 expressions; a tool call whose raw or decoded
	// argument text matches any of them is aborted the moment the match
	// appears in the decoded stream and re-checked at emission.
	DenyPatterns []string `yaml:"deny_patterns,omitempty" json:"deny_patterns,omitempty"`

	denyRes []*regexp.Regexp
	digest  string
}

// ToolPolicy is the policy for one allowed tool.
type ToolPolicy struct {
	// Args constrains named arguments. Constraints are merged into the
	// client's JSON schema for the tool so llama.cpp's schema-to-grammar
	// compiler turns them into sampler rules.
	Args map[string]ArgPolicy `yaml:"args,omitempty" json:"args,omitempty"`
	// DenyAfterUntrusted removes the tool from the grammar once untrusted
	// tool output enters the context window.
	DenyAfterUntrusted bool `yaml:"deny_after_untrusted,omitempty" json:"deny_after_untrusted,omitempty"`
	// OutputTrust overrides ztd's trust classification of this tool's output:
	// "untrusted", "trusted", "sensitive", or "" (classify by name).
	OutputTrust string `yaml:"output_trust,omitempty" json:"output_trust,omitempty"`
}

// ArgPolicy constrains one string or numeric argument.
type ArgPolicy struct {
	Enum      []string `yaml:"enum,omitempty" json:"enum,omitempty"`
	Pattern   string   `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	MaxLength int      `yaml:"max_length,omitempty" json:"max_length,omitempty"`
	Minimum   *float64 `yaml:"minimum,omitempty" json:"minimum,omitempty"`
	Maximum   *float64 `yaml:"maximum,omitempty" json:"maximum,omitempty"`

	re *regexp.Regexp
}

func (ap ArgPolicy) hasStringConstraint() bool {
	return len(ap.Enum) > 0 || ap.Pattern != "" || ap.MaxLength > 0
}

func (ap ArgPolicy) hasNumericConstraint() bool {
	return ap.Minimum != nil || ap.Maximum != nil
}

// LoadPolicy reads and validates a YAML or JSON policy file (bounded to
// MaxPolicyBytes).
func LoadPolicy(path string) (*Policy, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("engine: open policy: %w", err)
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, MaxPolicyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("engine: read policy: %w", err)
	}
	if len(raw) > MaxPolicyBytes {
		return nil, fmt.Errorf("%w: policy exceeds %d bytes", constants.ErrEnginePolicyInvalid, MaxPolicyBytes)
	}
	return ParsePolicy(raw)
}

// ParsePolicy validates a policy document. Any unknown field, trailing YAML
// document, invalid regex, contradictory bound, or wrong version fails closed.
func ParsePolicy(raw []byte) (*Policy, error) {
	var p Policy
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrEnginePolicyInvalid, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: policy must contain a single YAML document", constants.ErrEnginePolicyInvalid)
	}
	if p.Version != PolicyVersion {
		return nil, fmt.Errorf("%w: version %q, want %q", constants.ErrEnginePolicyInvalid, p.Version, PolicyVersion)
	}
	for name, tp := range p.Tools {
		if strings.TrimSpace(name) == "" || name != strings.TrimSpace(name) {
			return nil, fmt.Errorf("%w: invalid tool name %q", constants.ErrEnginePolicyInvalid, name)
		}
		switch tp.OutputTrust {
		case "", "trusted", "untrusted", "sensitive":
		default:
			return nil, fmt.Errorf("%w: tool %q: unsupported output_trust %q", constants.ErrEnginePolicyInvalid, name, tp.OutputTrust)
		}
		for arg, ap := range tp.Args {
			if strings.TrimSpace(arg) == "" || arg != strings.TrimSpace(arg) {
				return nil, fmt.Errorf("%w: tool %q: invalid argument name %q", constants.ErrEnginePolicyInvalid, name, arg)
			}
			validated, err := validateArgPolicy(name, arg, ap)
			if err != nil {
				return nil, err
			}
			tp.Args[arg] = validated
		}
		p.Tools[name] = tp
	}
	for _, pat := range p.DenyPatterns {
		if pat == "" {
			return nil, fmt.Errorf("%w: deny pattern must not be empty", constants.ErrEnginePolicyInvalid)
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("%w: deny pattern %q: %w", constants.ErrEnginePolicyInvalid, pat, err)
		}
		p.denyRes = append(p.denyRes, re)
	}
	canon, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("%w: canonicalize: %w", constants.ErrEnginePolicyInvalid, err)
	}
	sum := sha256.Sum256(canon)
	p.digest = hex.EncodeToString(sum[:])
	return &p, nil
}

func validateArgPolicy(toolName, arg string, ap ArgPolicy) (ArgPolicy, error) {
	if ap.hasStringConstraint() && ap.hasNumericConstraint() {
		return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: cannot mix string and numeric constraints", constants.ErrEnginePolicyInvalid, toolName, arg)
	}
	if ap.MaxLength < 0 {
		return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: negative max_length", constants.ErrEnginePolicyInvalid, toolName, arg)
	}
	if ap.Pattern != "" {
		if !strings.HasPrefix(ap.Pattern, "^") || !strings.HasSuffix(ap.Pattern, "$") {
			return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: pattern must be anchored with ^ and $", constants.ErrEnginePolicyInvalid, toolName, arg)
		}
		if ap.MaxLength > 0 {
			// llama.cpp's schema-to-grammar compiler ignores maxLength when a
			// pattern is present; keeping both would let the grammar admit
			// strings that emission denies.
			return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: put the length bound in the pattern instead of max_length", constants.ErrEnginePolicyInvalid, toolName, arg)
		}
		re, err := regexp.Compile(ap.Pattern)
		if err != nil {
			return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: %w", constants.ErrEnginePolicyInvalid, toolName, arg, err)
		}
		ap.re = re
	}
	if ap.Minimum != nil && (math.IsNaN(*ap.Minimum) || math.IsInf(*ap.Minimum, 0)) {
		return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: minimum must be finite", constants.ErrEnginePolicyInvalid, toolName, arg)
	}
	if ap.Maximum != nil && (math.IsNaN(*ap.Maximum) || math.IsInf(*ap.Maximum, 0)) {
		return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: maximum must be finite", constants.ErrEnginePolicyInvalid, toolName, arg)
	}
	if ap.Minimum != nil && ap.Maximum != nil && *ap.Minimum > *ap.Maximum {
		return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: minimum exceeds maximum", constants.ErrEnginePolicyInvalid, toolName, arg)
	}
	seenEnum := make(map[string]struct{}, len(ap.Enum))
	for _, val := range ap.Enum {
		if _, dup := seenEnum[val]; dup {
			return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: duplicate enum value %q", constants.ErrEnginePolicyInvalid, toolName, arg, val)
		}
		seenEnum[val] = struct{}{}
		if ap.re != nil && !ap.re.MatchString(val) {
			return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: enum value %q does not match pattern", constants.ErrEnginePolicyInvalid, toolName, arg, val)
		}
		if ap.MaxLength > 0 && utf8.RuneCountInString(val) > ap.MaxLength {
			return ArgPolicy{}, fmt.Errorf("%w: tool %q arg %q: enum value %q exceeds max_length", constants.ErrEnginePolicyInvalid, toolName, arg, val)
		}
	}
	return ap, nil
}

// Digest is the lowercase hex SHA-256 of the policy's canonical JSON form.
func (p *Policy) Digest() string { return p.digest }

// CompiledToolSchema captures the closed property set and required fields of a
// compiled tool schema for independent Go-side validation at emission.
type CompiledToolSchema struct {
	Declared map[string]bool
	Required map[string]bool
}

// Compiled is the per-request result of compiling the policy against the tools
// a client offered.
type Compiled struct {
	// Tools are passed to the chat template and the grammar compiler.
	Tools []OpenAITool
	// Allowed maps each compiled tool name to its policy.
	Allowed map[string]ToolPolicy
	// Schemas maps each compiled tool name to its declared and required fields.
	Schemas map[string]CompiledToolSchema
	// Removed lists offered tools the policy withheld, with the reason.
	Removed map[string]string
	// Tainted is true when untrusted tool output is in the context, so the
	// stricter post-taint tool set was compiled.
	Tainted bool
}

// Offered returns the sorted names of every tool the client offered.
func (c *Compiled) Offered() []string {
	names := make([]string, 0, len(c.Allowed)+len(c.Removed))
	for n := range c.Allowed {
		names = append(names, n)
	}
	for n := range c.Removed {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Compile narrows the offered tools to the policy and merges argument
// constraints into each tool's JSON schema. Every compiled schema closes
// additionalProperties and rejects schema-bypass keywords so the grammar admits
// no argument the client did not declare.
func (p *Policy) Compile(offered []OpenAITool, tainted bool) (*Compiled, error) {
	c := &Compiled{
		Allowed: make(map[string]ToolPolicy),
		Schemas: make(map[string]CompiledToolSchema),
		Removed: make(map[string]string),
		Tainted: tainted,
	}
	seen := make(map[string]struct{}, len(offered))
	for _, t := range offered {
		name := strings.TrimSpace(t.Function.Name)
		if name == "" || name != t.Function.Name {
			return nil, fmt.Errorf("%w: offered tool has invalid name %q", constants.ErrEnginePolicyInvalid, t.Function.Name)
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("%w: duplicate offered tool %q", constants.ErrEnginePolicyInvalid, name)
		}
		seen[name] = struct{}{}

		if t.Type != "" && t.Type != "function" {
			c.Removed[name] = "only function tools are supported"
			continue
		}
		tp, ok := p.Tools[name]
		if !ok {
			c.Removed[name] = "tool is not in the engine policy"
			continue
		}
		if tainted && tp.DenyAfterUntrusted {
			c.Removed[name] = "tool is withheld after untrusted tool output entered the context"
			continue
		}
		params, meta, err := constrainSchema(t.Function.Parameters, tp)
		if err != nil {
			return nil, fmt.Errorf("%w: tool %q: %w", constants.ErrEnginePolicyInvalid, name, err)
		}
		t.Type = "function"
		t.Function.Parameters = params
		c.Tools = append(c.Tools, t)
		c.Allowed[name] = tp
		c.Schemas[name] = meta
	}
	return c, nil
}

// constrainSchema merges static policy constraints into an arbitrary external
// tool's JSON Schema (INV-TYPE-01 boundary: external client tool schemas carry
// open-ended JSON Schema properties that cannot be represented as a fixed Go
// struct without dropping valid schema facets).
func constrainSchema(raw json.RawMessage, tp ToolPolicy) (json.RawMessage, CompiledToolSchema, error) {
	schema := make(map[string]any)
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &schema); err != nil {
			return nil, CompiledToolSchema{}, fmt.Errorf("parameters: %w", err)
		}
		if schema == nil {
			return nil, CompiledToolSchema{}, fmt.Errorf("parameters must be a JSON object")
		}
	}
	for _, kw := range disallowedSchemaKeywords {
		if _, exists := schema[kw]; exists {
			return nil, CompiledToolSchema{}, fmt.Errorf("unsupported schema keyword %q", kw)
		}
	}
	if t, ok := schema["type"]; ok && t != "object" {
		return nil, CompiledToolSchema{}, fmt.Errorf("parameters type %v, want object", t)
	}
	schema["type"] = "object"

	props := make(map[string]any)
	if rawProps, ok := schema["properties"]; ok && rawProps != nil {
		m, ok := rawProps.(map[string]any)
		if !ok {
			return nil, CompiledToolSchema{}, fmt.Errorf("parameters.properties must be a JSON object")
		}
		props = m
	}

	declared := make(map[string]bool, len(props))
	for k, v := range props {
		if _, ok := v.(map[string]any); !ok {
			return nil, CompiledToolSchema{}, fmt.Errorf("property %q schema must be a JSON object", k)
		}
		declared[k] = true
	}

	required := make(map[string]bool)
	if rawReq, ok := schema["required"]; ok && rawReq != nil {
		list, ok := rawReq.([]any)
		if !ok {
			return nil, CompiledToolSchema{}, fmt.Errorf("parameters.required must be an array of strings")
		}
		for _, item := range list {
			field, ok := item.(string)
			if !ok || !declared[field] {
				return nil, CompiledToolSchema{}, fmt.Errorf("required field %v is not a declared property", item)
			}
			required[field] = true
		}
	}

	for arg, ap := range tp.Args {
		prop, ok := props[arg].(map[string]any)
		if !ok || prop == nil {
			return nil, CompiledToolSchema{}, fmt.Errorf("policy constrains argument %q the tool does not declare", arg)
		}
		for _, kw := range disallowedSchemaKeywords {
			if _, exists := prop[kw]; exists {
				return nil, CompiledToolSchema{}, fmt.Errorf("property %q uses unsupported schema keyword %q", arg, kw)
			}
		}
		if len(ap.Enum) > 0 {
			enum := make([]any, len(ap.Enum))
			for i, v := range ap.Enum {
				enum[i] = v
			}
			prop["enum"] = enum
		}
		if ap.Pattern != "" {
			prop["pattern"] = ap.Pattern
		}
		if ap.MaxLength > 0 {
			prop["maxLength"] = ap.MaxLength
		}
		if ap.Minimum != nil {
			prop["minimum"] = *ap.Minimum
		}
		if ap.Maximum != nil {
			prop["maximum"] = *ap.Maximum
		}
		props[arg] = prop
	}

	schema["properties"] = props
	schema["additionalProperties"] = false

	encoded, err := json.Marshal(schema)
	if err != nil {
		return nil, CompiledToolSchema{}, fmt.Errorf("encode schema: %w", err)
	}
	return encoded, CompiledToolSchema{Declared: declared, Required: required}, nil
}

// CheckArgs re-validates a complete call's arguments against the policy in Go,
// independent of the sampler grammar: allowed tool, required fields, closed
// property set, strict argument types, enum/pattern/length/range constraints,
// and deny patterns over both raw JSON text and decoded string values.
func (p *Policy) CheckArgs(name string, rawArgs string, args map[string]any, c *Compiled) error {
	tp, ok := c.Allowed[name]
	if !ok {
		return fmt.Errorf("tool %q is not allowed by policy", name)
	}
	meta := c.Schemas[name]
	for req := range meta.Required {
		v, present := args[req]
		if !present || v == nil {
			return fmt.Errorf("required argument %q is missing for tool %q", req, name)
		}
	}
	for k := range args {
		if !meta.Declared[k] {
			return fmt.Errorf("argument %q is not declared for tool %q", k, name)
		}
	}
	for arg, ap := range tp.Args {
		v, present := args[arg]
		if !present {
			continue
		}
		if ap.hasStringConstraint() {
			val, ok := v.(string)
			if !ok {
				return fmt.Errorf("argument %q of %q must be a string", arg, name)
			}
			if len(ap.Enum) > 0 && !containsString(ap.Enum, val) {
				return fmt.Errorf("argument %q of %q is outside its allowed values", arg, name)
			}
			if ap.re != nil && !ap.re.MatchString(val) {
				return fmt.Errorf("argument %q of %q does not match its pattern", arg, name)
			}
			if ap.MaxLength > 0 && utf8.RuneCountInString(val) > ap.MaxLength {
				return fmt.Errorf("argument %q of %q exceeds %d characters", arg, name, ap.MaxLength)
			}
		}
		if ap.hasNumericConstraint() {
			val, ok := v.(float64)
			if !ok || math.IsNaN(val) || math.IsInf(val, 0) {
				return fmt.Errorf("argument %q of %q must be a finite number", arg, name)
			}
			if ap.Minimum != nil && val < *ap.Minimum {
				return fmt.Errorf("argument %q of %q is below its minimum", arg, name)
			}
			if ap.Maximum != nil && val > *ap.Maximum {
				return fmt.Errorf("argument %q of %q is above its maximum", arg, name)
			}
		}
	}
	if re := p.matchDeny(rawArgs); re != "" {
		return fmt.Errorf("raw arguments of %q match deny pattern %q", name, re)
	}
	for _, s := range flattenStrings(args) {
		if re := p.matchDeny(s); re != "" {
			return fmt.Errorf("argument of %q matches deny pattern %q", name, re)
		}
	}
	return nil
}

// matchDeny returns the first deny pattern matching s, or "".
func (p *Policy) matchDeny(s string) string {
	for _, re := range p.denyRes {
		if re.MatchString(s) {
			return re.String()
		}
	}
	return ""
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func flattenStrings(v any) []string {
	var out []string
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case string:
			out = append(out, t)
		case map[string]any:
			for k, e := range t {
				out = append(out, k)
				walk(e)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}
