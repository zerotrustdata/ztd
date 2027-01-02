// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

package llama

/*
#include <stdlib.h>
#include "shim.h"
*/
import "C"

import (
	"encoding/json"
	"unsafe"

	"github.com/zerotrustdata/ztd/internal/services/engine"
)

const (
	vocabCapImStart     uint32 = C.ZTDE_VOCAB_CAP_IM_START
	vocabCapImEnd       uint32 = C.ZTDE_VOCAB_CAP_IM_END
	vocabCapThink       uint32 = C.ZTDE_VOCAB_CAP_THINK
	vocabCapThinkEnd    uint32 = C.ZTDE_VOCAB_CAP_THINK_END
	vocabCapToolCall    uint32 = C.ZTDE_VOCAB_CAP_TOOL_CALL
	vocabCapToolCallEnd uint32 = C.ZTDE_VOCAB_CAP_TOOL_CALL_END
	vocabCapToolResp    uint32 = C.ZTDE_VOCAB_CAP_TOOL_RESP
	vocabCapToolRespEnd uint32 = C.ZTDE_VOCAB_CAP_TOOL_RESP_END
)

type parsedTemplateSample struct {
	Prompt           string         `json:"prompt"`
	GenerationPrompt string         `json:"generation_prompt"`
	Grammar          string         `json:"grammar"`
	ChatFormat       string         `json:"chat_format"`
	ThinkingStartTag string         `json:"thinking_start_tag"`
	ThinkingEndTags  []string       `json:"thinking_end_tags"`
	Message          engine.Message `json:"message"`
}

type reasoningBudgetSimResult struct {
	EmittedTokens          []int32 `json:"emitted_tokens"`
	Forced                 bool    `json:"forced"`
	ReasoningTokensEmitted int     `json:"reasoning_tokens_emitted"`
	FinalState             string  `json:"final_state"`
}

func simulateReasoningBudget(startSeq, endSeq, msgSeq, prefillSeq, genSeq []int32, budget int) (reasoningBudgetSimResult, error) {
	ptr := func(s []int32) (*C.int32_t, C.int32_t) {
		if len(s) == 0 {
			return nil, 0
		}
		return (*C.int32_t)(unsafe.Pointer(&s[0])), C.int32_t(len(s))
	}
	sp, sn := ptr(startSeq)
	ep, en := ptr(endSeq)
	mp, mn := ptr(msgSeq)
	pp, pn := ptr(prefillSeq)
	gp, gn := ptr(genSeq)

	var cerr *C.char
	raw := C.ztde_reasoning_budget_simulate(sp, sn, ep, en, mp, mn, pp, pn, gp, gn, C.int32_t(budget), &cerr)
	if raw == nil {
		return reasoningBudgetSimResult{}, takeErr(cerr)
	}
	var out reasoningBudgetSimResult
	if err := json.Unmarshal([]byte(takeStr(raw)), &out); err != nil {
		return reasoningBudgetSimResult{}, err
	}
	return out, nil
}

func resolveChatTemplate(arch, defaultTmpl, toolUseTmpl string, caps uint32) string {
	ca := C.CString(arch)
	defer C.free(unsafe.Pointer(ca))
	cd := C.CString(defaultTmpl)
	defer C.free(unsafe.Pointer(cd))
	ct := C.CString(toolUseTmpl)
	defer C.free(unsafe.Pointer(ct))
	return takeStr(C.ztde_chat_template_resolve(ca, cd, ct, C.uint32_t(caps)))
}

func parseChatTemplateSample(tmplSrc, messagesJSON, toolsJSON, assistantRaw string) (parsedTemplateSample, error) {
	return parseChatTemplateSampleWithOptions(tmplSrc, messagesJSON, toolsJSON, assistantRaw, false, true, `"auto"`)
}

func parseChatTemplateSampleWithOptions(tmplSrc, messagesJSON, toolsJSON, assistantRaw string, normalizeMessages, parallelToolCalls bool, toolChoiceJSON string) (parsedTemplateSample, error) {
	ct := C.CString(tmplSrc)
	defer C.free(unsafe.Pointer(ct))
	cm := C.CString(messagesJSON)
	defer C.free(unsafe.Pointer(cm))
	cto := C.CString(toolsJSON)
	defer C.free(unsafe.Pointer(cto))
	cr := C.CString(assistantRaw)
	defer C.free(unsafe.Pointer(cr))
	ctc := C.CString(toolChoiceJSON)
	defer C.free(unsafe.Pointer(ctc))

	var cerr *C.char
	raw := C.ztde_chat_template_parse_sample(ct, cm, cto, cr, boolInt(normalizeMessages), boolInt(parallelToolCalls), ctc, &cerr)
	if raw == nil {
		return parsedTemplateSample{}, takeErr(cerr)
	}
	var out parsedTemplateSample
	if err := json.Unmarshal([]byte(takeStr(raw)), &out); err != nil {
		return parsedTemplateSample{}, err
	}
	return out, nil
}

type nemotronPayloadParts struct {
	Prefix string `json:"prefix"`
	Suffix string `json:"suffix"`
}

func formatNemotronPayload(stateJSON, instructionsJSON, optionsJSON string) (nemotronPayloadParts, error) {
	cs := C.CString(stateJSON)
	defer C.free(unsafe.Pointer(cs))
	ci := C.CString(instructionsJSON)
	defer C.free(unsafe.Pointer(ci))
	co := C.CString(optionsJSON)
	defer C.free(unsafe.Pointer(co))

	var cerr *C.char
	raw := C.ztde_nemotron_format_payload(cs, ci, co, &cerr)
	if raw == nil {
		return nemotronPayloadParts{}, takeErr(cerr)
	}
	var out nemotronPayloadParts
	if err := json.Unmarshal([]byte(takeStr(raw)), &out); err != nil {
		return nemotronPayloadParts{}, err
	}
	return out, nil
}
