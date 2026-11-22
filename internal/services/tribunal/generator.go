// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package tribunal

import (
	"context"
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/agentpersona"
)

const (
	defaultOS = "linux"
)

// personaSystemPrompt renders one stage's registry persona.
func personaSystemPrompt(personas *agentpersona.Registry, id string) (string, error) {
	if personas == nil {
		return "", fmt.Errorf("tribunal: personas: %w", constants.ErrMissingRequiredField)
	}
	persona, err := personas.Get(id)
	if err != nil {
		return "", fmt.Errorf("tribunal: persona %s: %w", id, err)
	}
	return persona.SystemPrompt(), nil
}

// contextBlock renders the execution context and the caller's request.
func contextBlock(req Request) string {
	var b strings.Builder
	osName := req.OS
	if osName == "" {
		osName = defaultOS
	}
	fmt.Fprintf(&b, "<system_context>\nOS: %s\nExecution: direct executable argv (no shell)\n", osName)
	if req.WorkingDirectory != "" {
		fmt.Fprintf(&b, "Working directory: %s\n", req.WorkingDirectory)
	}
	b.WriteString("</system_context>\n\n")
	if req.Guidelines != "" {
		fmt.Fprintf(&b, "<guidelines>\n%s\n</guidelines>\n\n", req.Guidelines)
	}
	fmt.Fprintf(&b, "<request>\n%s\n</request>\n", req.Request)
	return b.String()
}

// authoredArguments is the part of a run_shell_command argument set a model
// authors; orchestration composes timeout and working_dir.
type authoredArguments struct {
	Command string
	Args    []string
}

// nemesisRoundTwo is Nemesis's round 2 lens: the adversarial seat reads the
// emerging consensus as an attack surface rather than converging on it.
const nemesisRoundTwo = "\nYou are still the only adversarial seat. Evaluate the emerging consensus against the request. When a proposal carries a real semantic flaw (a wrong option, a missed edge case, the wrong tool for the target), back it: adopt that proposal exactly so its support grows, or answer with your own plausible flaw. When every proposal is clean and no plausible flaw exists, adopt the strongest proposal exactly. Never attack on style alone; a contrived attack degrades the signal.\n"

// generationPrompt is member's user prompt for one round. Round 2 shows the
// round 1 clusters anonymized with their support so the honest members can
// converge and Nemesis can attack the emerging consensus.
func generationPrompt(req Request, member Member, prior []Cluster) string {
	var b strings.Builder
	b.WriteString(contextBlock(req))
	if len(prior) > 0 {
		b.WriteString("\nThe panel did not agree in round 1. Its anonymized proposals were:\n")
		for _, cluster := range prior {
			fmt.Fprintf(&b, "[%s] (support: %d)\n%s\n", cluster.ID, len(cluster.Members), authoredMarkdown(cluster.Arguments))
		}
		if member == MemberNemesis {
			b.WriteString(nemesisRoundTwo)
		} else {
			b.WriteString("\nWrite the single best run_shell_command argument set for the request; you may adopt a proposal or improve it.\n")
		}
	}
	b.WriteString("\nRespond now with the Command line and the Arguments list. The command executes directly without a shell.")
	return b.String()
}

// generate runs one sealed generation round. Each member sees only its own
// L1 failures and retries until allowed or exhausted. Only allowed arguments
// enter the vote; a member whose answer is invalid abstains at once, with no
// retry, and an exhausted member abstains.
func generate(ctx context.Context, cfg Config, req Request, round uint32, prior []Cluster) ([]Candidate, error) {
	candidates := make([]Candidate, 0, len(AllMembers))
	for _, member := range AllMembers {
		candidate := Candidate{Member: member, Round: round}
		memberPrompt := generationPrompt(req, member, prior)
		system, err := personaSystemPrompt(cfg.Personas, string(member))
		if err != nil {
			return nil, err
		}
		for attempt := 0; attempt < candidateMaxAttempts; attempt++ {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("tribunal: generate round %d %s: %w", round, member, err)
			}
			reply, err := cfg.Inferer.Infer(ctx, Call{
				Stage: StageGenerate, Persona: string(member), Round: round,
				System: system, User: memberPrompt,
			})
			if err != nil {
				return nil, fmt.Errorf("tribunal: generate round %d %s: %w", round, member, err)
			}
			answer, err := readProposal(reply)
			if err != nil {
				break
			}
			arguments := models.RunShellCommandRequest{
				Command: answer.Command, Args: answer.Args,
				Timeout: req.TimeoutSeconds, WorkingDir: req.WorkingDirectory,
			}
			if feedback := doctrineFeedback(cfg.Doctrine, arguments); feedback != "" {
				memberPrompt += "\n\n" + feedback
				continue
			}
			candidate.Arguments = arguments
			break
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

// readProposal reads a member's markdown proposal (generationContract).
func readProposal(reply Reply) (authoredArguments, error) {
	answer, err := generationContract.Parse(reply.Text)
	if err != nil {
		return authoredArguments{}, answerInvalid(err)
	}
	return authoredArgumentsFrom(answer, reply.FinishReason)
}
