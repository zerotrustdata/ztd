// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

// TriageComplexity is a typed string for triage complexity levels.
type TriageComplexity string

const (
	TriageComplexitySimple  TriageComplexity = "simple"
	TriageComplexityComplex TriageComplexity = "complex"
)

// TriageConfidence is a typed string for triage confidence levels.
type TriageConfidence string

const (
	TriageConfidenceHigh TriageConfidence = "high"
	TriageConfidenceLow  TriageConfidence = "low"
)

// TriageIntent is a typed string for triage intent classifications.
type TriageIntent string

const (
	TriageIntentInformation TriageIntent = "information"
	TriageIntentAction      TriageIntent = "action"
	TriageIntentUnknown     TriageIntent = "unknown"
)

// TriagePosture is a typed string for triage posture classifications.
type TriagePosture string

const (
	TriagePostureNormal      TriagePosture = "normal"
	TriagePostureEscalated   TriagePosture = "escalated"
	TriagePostureAdversarial TriagePosture = "adversarial"
	TriagePostureConfused    TriagePosture = "confused"
)

// AgentName is a typed string for agent persona identifiers.
type AgentName string

const (
	AgentNameSage AgentName = "sage"
	AgentNameDash AgentName = "dash"
)

// AgentBinary is a typed string for external AI agent binary identifiers.
type AgentBinary string

const (
	AgentBinaryClaude   AgentBinary = "claude"
	AgentBinaryCline    AgentBinary = "cline"
	AgentBinaryCodex    AgentBinary = "codex"
	AgentBinaryCursor   AgentBinary = "cursor"
	AgentBinaryDevin    AgentBinary = "devin"
	AgentBinaryGemini   AgentBinary = "gemini"
	AgentBinaryGoose    AgentBinary = "goose"
	AgentBinaryHermes   AgentBinary = "hermes"
	AgentBinaryOpenClaw AgentBinary = "openclaw"
	AgentBinaryOpenCode AgentBinary = "opencode"
	AgentBinaryVSCode   AgentBinary = "vscode"
)
