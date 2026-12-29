// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0
// src/lib/api.ts
var e = class extends Error {
	status;
	body;
	constructor(e, t, n) {
		super(t), this.name = "ApiError", this.status = e, this.body = n;
	}
}, t = /* @__PURE__ */ new Set();
function n(e) {
	return t.add(e), () => t.delete(e);
}
var r = "";
function i(e, t = r) {
	return t ? `${t.replace(/\/+$/, "")}${e.startsWith("/") ? e : `/${e}`}` : e;
}
async function a(n, a = {}) {
	let { method: o = "GET", body: s, sessionBound: c = !0, signal: l, baseUrl: u } = a, d = {
		method: o,
		credentials: "include",
		signal: l
	};
	s !== void 0 && (d.headers = { "Content-Type": "application/json" }, d.body = JSON.stringify(s));
	let f = await fetch(i(n, u ?? r), d), p = await f.text(), m;
	if (p) try {
		m = JSON.parse(p);
	} catch {
		m = p;
	}
	if (!f.ok) throw f.status === 401 && c && t.forEach((e) => {
		try {
			e();
		} catch {}
	}), new e(f.status, function(e, t) {
		if (e && typeof e == "object") {
			if (typeof e.error == "string" && e.error) return e.error;
			if (typeof e.message == "string" && e.message) return e.message;
			if (typeof e.detail == "string" && e.detail) return e.detail;
		}
		return t;
	}(m, `HTTP ${f.status}`), m);
	return m;
}
var o = {
	get: (e, t) => a(e, {
		...t,
		method: "GET"
	}),
	post: (e, t, n) => a(e, {
		...n,
		method: "POST",
		body: t ?? {}
	}),
	del: (e, t) => a(e, {
		...t,
		method: "DELETE"
	})
};
// src/lib/liveness.ts
function s(e) {
	let { operator_id: t, last_heartbeat_at: n, stale_at: r } = e;
	return typeof t != "string" || typeof n != "string" ? null : {
		operator_id: t,
		last_heartbeat_at: n,
		stale_at: typeof r == "string" ? r : void 0
	};
}
function c(e, t) {
	return e.stale_at ? t > Date.parse(e.stale_at) ? "stale" : "active" : e.status;
}
function l(e, t) {
	return e.map((e) => e.id === t.operator_id ? {
		...e,
		last_heartbeat_at: t.last_heartbeat_at,
		stale_at: t.stale_at
	} : e);
}
function u(e, t) {
	let n = null;
	for (let r of e) {
		if (!r.stale_at) continue;
		let e = Date.parse(r.stale_at);
		e >= t && (n === null || e < n) && (n = e);
	}
	return n;
}
// src/lib/paths.ts
var d = encodeURIComponent, f = {
	health: "/api/v1/health",
	bootstrapStatus: "/api/v1/auth/bootstrap/status",
	logout: "/api/v1/auth/logout",
	usersMe: "/api/v1/users/me",
	sessionsMe: "/api/v1/auth/sessions/me",
	passkeys: "/api/v1/auth/passkeys",
	passkey: (e) => `/api/v1/auth/passkeys/${d(e)}`,
	consoleRegisterChallenge: "/api/v1/auth/passkeys/console/register/challenge",
	consoleRegisterVerify: "/api/v1/auth/passkeys/console/register/verify",
	consoleAuthenticateChallenge: "/api/v1/auth/passkeys/console/authenticate/challenge",
	consoleAuthenticateVerify: "/api/v1/auth/passkeys/console/authenticate/verify",
	enrollmentRegisterChallenge: "/api/v1/auth/passkeys/enrollment/register/challenge",
	enrollmentRegisterVerify: "/api/v1/auth/passkeys/enrollment/register/verify",
	approvals: "/api/v1/approvals",
	approvalChallenge: (e) => `/api/v1/approvals/${d(e)}/challenge`,
	approvalVerify: (e) => `/api/v1/approvals/${d(e)}/verify`,
	approvalsRespond: "/api/v1/approvals/respond",
	cliRecoveryStatus: (e) => `/api/v1/auth/cli/recovery/status?token=${d(e)}`,
	cliRecoveryApprove: "/api/v1/auth/cli/recovery/approve",
	platformEnrollmentsPending: "/api/v1/auth/platform-enrollments/pending",
	platformEnrollmentDecision: "/api/v1/auth/platform-enrollments/decision",
	platformEnrollmentsEnrolled: "/api/v1/auth/platform-enrollments/enrolled",
	platformEnrollmentReceipts: (e) => `/api/v1/auth/platform-enrollments/receipts?request_id=${d(e)}`,
	operators: "/api/v1/operators",
	operator: (e) => `/api/v1/operators/${d(e)}`,
	operatorStop: (e) => `/api/v1/operators/${d(e)}/stop`,
	operatorsBind: "/api/v1/operators/bind",
	operatorsUnbind: "/api/v1/operators/unbind",
	sseStream: "/api/v1/sse/stream",
	auditEvents: "/api/v1/audit/events",
	auditConsensusVotes: "/api/v1/audit/consensus-votes",
	auditSummary: "/api/v1/audit/summary",
	auditVerify: "/api/v1/audit/verify",
	apiSpec: "/swagger/doc.json",
	operatorBinary: (e) => `/.well-known/ztd/bin/${e}`,
	deviceLinkKeys: "/api/v1/auth/device-link-keys",
	evalCatalog: "/api/v1/eval/manage/catalog",
	evalExec: "/api/v1/eval/manage/exec",
	evalTasks: "/api/v1/eval/manage/tasks",
	evalTask: (e) => `/api/v1/eval/manage/tasks/${d(e)}`,
	evalTaskCancel: (e) => `/api/v1/eval/manage/tasks/${d(e)}/cancel`
}, 
// src/generated/events.ts
p = Object.freeze({
	AI_EVAL_ASSIGNMENT_COMPLETED: "ztd.v1.ai.eval.assignment.completed",
	AI_EVAL_ASSIGNMENT_STARTED: "ztd.v1.ai.eval.assignment.started",
	AI_EVAL_CYCLE_COMPLETED: "ztd.v1.ai.eval.cycle.completed",
	AI_EVAL_CYCLE_STARTED: "ztd.v1.ai.eval.cycle.started",
	AI_EVAL_HEARTBEAT: "ztd.v1.ai.eval.heartbeat",
	AI_EVAL_METRIC_AVAILABLE: "ztd.v1.ai.eval.metric.available",
	AI_EVAL_MODEL_ROLE_INVOKED: "ztd.v1.ai.eval.model_role.invoked",
	AI_EVAL_PROOF_AVAILABLE: "ztd.v1.ai.eval.proof.available",
	AI_EVAL_PUBLICATION_COMPLETED: "ztd.v1.ai.eval.publication.completed",
	AI_EVAL_STOP_REQUESTED: "ztd.v1.ai.eval.stop.requested",
	AI_EVAL_TOOL_CALL_FANNED_OUT: "ztd.v1.ai.eval.tool_call.fanned_out",
	AI_EVAL_VERIFIER_COMPLETED: "ztd.v1.ai.eval.verifier.completed",
	AI_LLM_CHAT_FILTER_EVENT: "ztd.v1.ai.llm.chat.filter.updated",
	APP_AGENT_STATUS_UPDATED: "ztd.v1.app.agent.status.updated",
	APP_CASE_CREATED: "ztd.v1.app.case.created",
	APP_CASE_DELETED: "ztd.v1.app.case.deleted",
	APP_CASE_UPDATED: "ztd.v1.app.case.updated",
	APP_DOCUMENT_DELETE_REQUESTED: "ztd.v1.app.document.delete.requested",
	APP_DOCUMENT_UPDATE_REQUESTED: "ztd.v1.app.document.update.requested",
	APP_INVESTIGATION_CREATED: "ztd.v1.app.investigation.created",
	APP_INVESTIGATION_UPDATED: "ztd.v1.app.investigation.updated",
	APP_RUN_STATUS_UPDATED: "ztd.v1.app.run.status.updated",
	APP_TASK_COMPLETED: "ztd.v1.app.task.completed",
	CONSENSUS_VOTE_RECORDED: "ztd.v1.consensus.vote.recorded",
	MODEL_PROVENANCE_ATTESTATION_RECORDED: "ztd.v1.inference.model.provenance.attestation.recorded",
	OPERATOR_A2A_CALL_REQUESTED: "ztd.v1.operator.a2a.call.requested",
	OPERATOR_AUDIT_AI_RECORD_REQUESTED: "ztd.v1.operator.audit.ai.record.requested",
	OPERATOR_AUDIT_AI_RECORDED: "ztd.v1.operator.audit.ai.recorded",
	OPERATOR_AUDIT_COMMAND_RECORD_REQUESTED: "ztd.v1.operator.audit.command.record.requested",
	OPERATOR_AUDIT_COMMAND_RECORDED: "ztd.v1.operator.audit.command.recorded",
	OPERATOR_AUDIT_DIRECT_COMMAND_RECORD_REQUESTED: "ztd.v1.operator.audit.direct.command.record.requested",
	OPERATOR_AUDIT_DIRECT_COMMAND_RECORDED: "ztd.v1.operator.audit.direct.command.recorded",
	OPERATOR_AUDIT_DIRECT_COMMAND_RESULT_RECORD_REQUESTED: "ztd.v1.operator.audit.direct.command.result.record.requested",
	OPERATOR_AUDIT_DIRECT_COMMAND_RESULT_RECORDED: "ztd.v1.operator.audit.direct.command.result.recorded",
	OPERATOR_AUDIT_MCP_CALL_RECORD_REQUESTED: "ztd.v1.operator.audit.mcp.call.record.requested",
	OPERATOR_AUDIT_MCP_CALL_RECORDED: "ztd.v1.operator.audit.mcp.call.recorded",
	OPERATOR_AUDIT_USER_RECORD_REQUESTED: "ztd.v1.operator.audit.user.record.requested",
	OPERATOR_AUDIT_USER_RECORDED: "ztd.v1.operator.audit.user.recorded",
	OPERATOR_BOOTSTRAP_COMPLETED: "ztd.v1.operator.bootstrap.completed",
	OPERATOR_BOOTSTRAP_CONFIG_RECEIVED: "ztd.v1.operator.bootstrap.config.received",
	OPERATOR_BOOTSTRAP_FAILED: "ztd.v1.operator.bootstrap.failed",
	OPERATOR_BOOTSTRAP_RECEIVED: "ztd.v1.operator.bootstrap.received",
	OPERATOR_BOOTSTRAP_REQUESTED: "ztd.v1.operator.bootstrap.requested",
	OPERATOR_BOUND: "ztd.v1.operator.bound",
	OPERATOR_COMMAND_APPROVAL_GRANTED: "ztd.v1.operator.command.approval.granted",
	OPERATOR_COMMAND_APPROVAL_PREPARING: "ztd.v1.operator.command.approval.preparing",
	OPERATOR_COMMAND_APPROVAL_REJECTED: "ztd.v1.operator.command.approval.rejected",
	OPERATOR_COMMAND_APPROVAL_REQUESTED: "ztd.v1.operator.command.approval.requested",
	OPERATOR_COMMAND_CANCEL_ACKNOWLEDGED: "ztd.v1.operator.command.cancel.acknowledged",
	OPERATOR_COMMAND_CANCEL_FAILED: "ztd.v1.operator.command.cancel.failed",
	OPERATOR_COMMAND_CANCEL_REQUESTED: "ztd.v1.operator.command.cancel.requested",
	OPERATOR_COMMAND_CANCELLED: "ztd.v1.operator.command.cancelled",
	OPERATOR_COMMAND_COMPLETED: "ztd.v1.operator.command.completed",
	OPERATOR_COMMAND_EXECUTION: "ztd.v1.operator.command.execution.started",
	OPERATOR_COMMAND_FAILED: "ztd.v1.operator.command.failed",
	OPERATOR_COMMAND_OUTPUT_RECEIVED: "ztd.v1.operator.command.output.received",
	OPERATOR_COMMAND_REQUESTED: "ztd.v1.operator.command.requested",
	OPERATOR_COMMAND_RESULT: "ztd.v1.operator.command.result.completed",
	OPERATOR_COMMAND_STARTED: "ztd.v1.operator.command.started",
	OPERATOR_COMMAND_STATUS_UPDATED_CANCELLED: "ztd.v1.operator.command.status.updated.cancelled",
	OPERATOR_COMMAND_STATUS_UPDATED_COMPLETED: "ztd.v1.operator.command.status.updated.completed",
	OPERATOR_COMMAND_STATUS_UPDATED_FAILED: "ztd.v1.operator.command.status.updated.failed",
	OPERATOR_COMMAND_STATUS_UPDATED_QUEUED: "ztd.v1.operator.command.status.updated.queued",
	OPERATOR_COMMAND_STATUS_UPDATED_RUNNING: "ztd.v1.operator.command.status.updated.running",
	OPERATOR_CONTEXT_CHANGED: "ztd.v1.operator.context.changed",
	OPERATOR_DEPLOY_COMPLETED: "ztd.v1.operator.deploy.completed",
	OPERATOR_DEPLOY_FAILED: "ztd.v1.operator.deploy.failed",
	OPERATOR_DEPLOY_REQUESTED: "ztd.v1.operator.deploy.requested",
	OPERATOR_DEVICE_REGISTERED: "ztd.v1.operator.device.registered",
	OPERATOR_EVAL_ANSWER_REQUESTED: "ztd.v1.operator.eval.answer.requested",
	OPERATOR_EVAL_WORKSPACE_SEED_COMPLETED: "ztd.v1.operator.eval.workspace.seed.completed",
	OPERATOR_EVAL_WORKSPACE_SEED_FAILED: "ztd.v1.operator.eval.workspace.seed.failed",
	OPERATOR_EVAL_WORKSPACE_SEED_REQUESTED: "ztd.v1.operator.eval.workspace.seed.requested",
	OPERATOR_FIELD_READ_ACCESS_DENIED: "ztd.v1.operator.field.read.access.denied",
	OPERATOR_FIELD_READ_ACCESS_GRANTED: "ztd.v1.operator.field.read.access.granted",
	OPERATOR_FIELD_READ_REQUESTED: "ztd.v1.operator.field.read.requested",
	OPERATOR_FILE_DIFF_FETCH_COMPLETED: "ztd.v1.operator.file.diff.fetch.completed",
	OPERATOR_FILE_DIFF_FETCH_FAILED: "ztd.v1.operator.file.diff.fetch.failed",
	OPERATOR_FILE_DIFF_FETCH_RECEIVED: "ztd.v1.operator.file.diff.fetch.received",
	OPERATOR_FILE_DIFF_FETCH_REQUESTED: "ztd.v1.operator.file.diff.fetch.requested",
	OPERATOR_FILE_DIFF_FETCH_STARTED: "ztd.v1.operator.file.diff.fetch.started",
	OPERATOR_FILE_EDIT_APPROVAL_FEEDBACK: "ztd.v1.operator.file.edit.approval.feedback",
	OPERATOR_FILE_EDIT_APPROVAL_GRANTED: "ztd.v1.operator.file.edit.approval.granted",
	OPERATOR_FILE_EDIT_APPROVAL_REJECTED: "ztd.v1.operator.file.edit.approval.rejected",
	OPERATOR_FILE_EDIT_APPROVAL_REQUESTED: "ztd.v1.operator.file.edit.approval.requested",
	OPERATOR_FILE_EDIT_COMPLETED: "ztd.v1.operator.file.edit.completed",
	OPERATOR_FILE_EDIT_FAILED: "ztd.v1.operator.file.edit.failed",
	OPERATOR_FILE_EDIT_REQUESTED: "ztd.v1.operator.file.edit.requested",
	OPERATOR_FILE_EDIT_STARTED: "ztd.v1.operator.file.edit.started",
	OPERATOR_FILE_EDIT_TIMEOUT: "ztd.v1.operator.file.edit.timeout",
	OPERATOR_FILE_HISTORY_FETCH_COMPLETED: "ztd.v1.operator.file.history.fetch.completed",
	OPERATOR_FILE_HISTORY_FETCH_FAILED: "ztd.v1.operator.file.history.fetch.failed",
	OPERATOR_FILE_HISTORY_FETCH_RECEIVED: "ztd.v1.operator.file.history.fetch.received",
	OPERATOR_FILE_HISTORY_FETCH_REQUESTED: "ztd.v1.operator.file.history.fetch.requested",
	OPERATOR_FILE_HISTORY_FETCH_STARTED: "ztd.v1.operator.file.history.fetch.started",
	OPERATOR_FILE_RESTORE_COMPLETED: "ztd.v1.operator.file.restore.completed",
	OPERATOR_FILE_RESTORE_FAILED: "ztd.v1.operator.file.restore.failed",
	OPERATOR_FILE_RESTORE_RECEIVED: "ztd.v1.operator.file.restore.received",
	OPERATOR_FILE_RESTORE_REQUESTED: "ztd.v1.operator.file.restore.requested",
	OPERATOR_FILESYSTEM_GREP_COMPLETED: "ztd.v1.operator.filesystem.grep.completed",
	OPERATOR_FILESYSTEM_GREP_FAILED: "ztd.v1.operator.filesystem.grep.failed",
	OPERATOR_FILESYSTEM_GREP_RECEIVED: "ztd.v1.operator.filesystem.grep.received",
	OPERATOR_FILESYSTEM_GREP_REQUESTED: "ztd.v1.operator.filesystem.grep.requested",
	OPERATOR_FILESYSTEM_GREP_STARTED: "ztd.v1.operator.filesystem.grep.started",
	OPERATOR_FILESYSTEM_LIST_COMPLETED: "ztd.v1.operator.filesystem.list.completed",
	OPERATOR_FILESYSTEM_LIST_FAILED: "ztd.v1.operator.filesystem.list.failed",
	OPERATOR_FILESYSTEM_LIST_RECEIVED: "ztd.v1.operator.filesystem.list.received",
	OPERATOR_FILESYSTEM_LIST_REQUESTED: "ztd.v1.operator.filesystem.list.requested",
	OPERATOR_FILESYSTEM_LIST_STARTED: "ztd.v1.operator.filesystem.list.started",
	OPERATOR_FILESYSTEM_READ_COMPLETED: "ztd.v1.operator.filesystem.read.completed",
	OPERATOR_FILESYSTEM_READ_FAILED: "ztd.v1.operator.filesystem.read.failed",
	OPERATOR_FILESYSTEM_READ_RECEIVED: "ztd.v1.operator.filesystem.read.received",
	OPERATOR_FILESYSTEM_READ_REQUESTED: "ztd.v1.operator.filesystem.read.requested",
	OPERATOR_FILESYSTEM_READ_STARTED: "ztd.v1.operator.filesystem.read.started",
	OPERATOR_HEARTBEAT_MISSED: "ztd.v1.operator.heartbeat.missed",
	OPERATOR_HEARTBEAT_RECEIVED: "ztd.v1.operator.heartbeat.received",
	OPERATOR_HEARTBEAT_REQUESTED: "ztd.v1.operator.heartbeat.requested",
	OPERATOR_HEARTBEAT_SENT: "ztd.v1.operator.heartbeat.sent",
	OPERATOR_HISTORY_FETCH_COMPLETED: "ztd.v1.operator.history.fetch.completed",
	OPERATOR_HISTORY_FETCH_FAILED: "ztd.v1.operator.history.fetch.failed",
	OPERATOR_HISTORY_FETCH_RECEIVED: "ztd.v1.operator.history.fetch.received",
	OPERATOR_HISTORY_FETCH_REQUESTED: "ztd.v1.operator.history.fetch.requested",
	OPERATOR_INFERENCE_COMPLETED: "ztd.v1.operator.inference.completed",
	OPERATOR_INFERENCE_FAILED: "ztd.v1.operator.inference.failed",
	OPERATOR_INFERENCE_PROGRESS_UPDATED: "ztd.v1.operator.inference.progress.updated",
	OPERATOR_INFERENCE_REQUESTED: "ztd.v1.operator.inference.requested",
	OPERATOR_INTENT_APPROVAL_GRANTED: "ztd.v1.operator.intent.approval.granted",
	OPERATOR_INTENT_APPROVAL_REJECTED: "ztd.v1.operator.intent.approval.rejected",
	OPERATOR_INTENT_APPROVAL_REQUESTED: "ztd.v1.operator.intent.approval.requested",
	OPERATOR_INTENT_DENIED: "ztd.v1.operator.intent.denied",
	OPERATOR_INTENT_GRANTED: "ztd.v1.operator.intent.granted",
	OPERATOR_INTENT_REQUESTED: "ztd.v1.operator.intent.requested",
	OPERATOR_INTENT_REVOKE_REQUESTED: "ztd.v1.operator.intent.revoke.requested",
	OPERATOR_INTENT_REVOKED: "ztd.v1.operator.intent.revoked",
	OPERATOR_LLAMA_CPP_MODEL_STAGE_COMPLETED: "ztd.v1.operator.llamacpp.model.stage.completed",
	OPERATOR_LLAMA_CPP_MODEL_STAGE_FAILED: "ztd.v1.operator.llamacpp.model.stage.failed",
	OPERATOR_LLAMA_CPP_MODEL_STAGE_REQUESTED: "ztd.v1.operator.llamacpp.model.stage.requested",
	OPERATOR_LOGS_FETCH_COMPLETED: "ztd.v1.operator.logs.fetch.completed",
	OPERATOR_LOGS_FETCH_FAILED: "ztd.v1.operator.logs.fetch.failed",
	OPERATOR_LOGS_FETCH_RECEIVED: "ztd.v1.operator.logs.fetch.received",
	OPERATOR_LOGS_FETCH_REQUESTED: "ztd.v1.operator.logs.fetch.requested",
	OPERATOR_MCP_CALL_REQUESTED: "ztd.v1.operator.mcp.call.requested",
	OPERATOR_MCP_PROMPT_GET_REQUESTED: "ztd.v1.operator.mcp.prompt.get.requested",
	OPERATOR_MCP_PROMPT_LIST_REQUESTED: "ztd.v1.operator.mcp.prompt.list.requested",
	OPERATOR_MCP_RESOURCE_LIST_REQUESTED: "ztd.v1.operator.mcp.resource.list.requested",
	OPERATOR_MCP_RESOURCE_READ_REQUESTED: "ztd.v1.operator.mcp.resource.read.requested",
	OPERATOR_MODEL_PROVENANCE_OBSERVATION_COMPLETED: "ztd.v1.operator.model.provenance.observation.completed",
	OPERATOR_MODEL_PROVENANCE_OBSERVATION_REQUESTED: "ztd.v1.operator.model.provenance.observation.requested",
	OPERATOR_NETWORK_PING_COMPLETED: "ztd.v1.operator.network.ping.completed",
	OPERATOR_NETWORK_PING_FAILED: "ztd.v1.operator.network.ping.failed",
	OPERATOR_NETWORK_PING_RECEIVED: "ztd.v1.operator.network.ping.received",
	OPERATOR_NETWORK_PING_REQUESTED: "ztd.v1.operator.network.ping.requested",
	OPERATOR_NETWORK_PORT_CHECK_COMPLETED: "ztd.v1.operator.network.port.check.completed",
	OPERATOR_NETWORK_PORT_CHECK_FAILED: "ztd.v1.operator.network.port.check.failed",
	OPERATOR_NETWORK_PORT_CHECK_RECEIVED: "ztd.v1.operator.network.port.check.received",
	OPERATOR_NETWORK_PORT_CHECK_REQUESTED: "ztd.v1.operator.network.port.check.requested",
	OPERATOR_NETWORK_PORT_CHECK_STARTED: "ztd.v1.operator.network.port.check.started",
	OPERATOR_NOTARY_APPROVAL_REQUESTED: "ztd.v1.operator.notary.approval.requested",
	OPERATOR_NOTARY_TRANSACTION_EXPIRED: "ztd.v1.operator.notary.transaction.expired",
	OPERATOR_OLLAMA_MODEL_COPY_COMPLETED: "ztd.v1.operator.ollama.model.copy.completed",
	OPERATOR_OLLAMA_MODEL_COPY_FAILED: "ztd.v1.operator.ollama.model.copy.failed",
	OPERATOR_OLLAMA_MODEL_COPY_REQUESTED: "ztd.v1.operator.ollama.model.copy.requested",
	OPERATOR_OLLAMA_MODEL_INVENTORY_COMPLETED: "ztd.v1.operator.ollama.model.inventory.completed",
	OPERATOR_OLLAMA_MODEL_INVENTORY_FAILED: "ztd.v1.operator.ollama.model.inventory.failed",
	OPERATOR_OLLAMA_MODEL_INVENTORY_REQUESTED: "ztd.v1.operator.ollama.model.inventory.requested",
	OPERATOR_OLLAMA_MODEL_PULL_COMPLETED: "ztd.v1.operator.ollama.model.pull.completed",
	OPERATOR_OLLAMA_MODEL_PULL_FAILED: "ztd.v1.operator.ollama.model.pull.failed",
	OPERATOR_OLLAMA_MODEL_PULL_REQUESTED: "ztd.v1.operator.ollama.model.pull.requested",
	OPERATOR_OLLAMA_MODEL_RELEASE_COMPLETED: "ztd.v1.operator.ollama.model.release.completed",
	OPERATOR_OLLAMA_MODEL_RELEASE_FAILED: "ztd.v1.operator.ollama.model.release.failed",
	OPERATOR_OLLAMA_MODEL_RELEASE_REQUESTED: "ztd.v1.operator.ollama.model.release.requested",
	OPERATOR_OLLAMA_MODEL_RESIDENCY_COMPLETED: "ztd.v1.operator.ollama.model.residency.completed",
	OPERATOR_OLLAMA_MODEL_RESIDENCY_FAILED: "ztd.v1.operator.ollama.model.residency.failed",
	OPERATOR_OLLAMA_MODEL_RESIDENCY_REQUESTED: "ztd.v1.operator.ollama.model.residency.requested",
	OPERATOR_PANEL_LIST_UPDATED: "ztd.v1.operator.panel.list.updated",
	OPERATOR_PROVIDER_BOUNDARY_OBSERVATION_COMPLETED: "ztd.v1.operator.provider.boundary.observation.completed",
	OPERATOR_PROVIDER_BOUNDARY_OBSERVATION_REQUESTED: "ztd.v1.operator.provider.boundary.observation.requested",
	OPERATOR_RECEIPT_RECORDED: "ztd.v1.operator.receipt.recorded",
	OPERATOR_REPUTATION_COMMITMENT_CREATED: "ztd.v1.operator.reputation.commitment.created",
	OPERATOR_REPUTATION_COMMITMENT_FAILED: "ztd.v1.operator.reputation.commitment.failed",
	OPERATOR_REPUTATION_COMMITMENT_VERIFIED: "ztd.v1.operator.reputation.commitment.verified",
	OPERATOR_REPUTATION_SLASH_TIER1: "ztd.v1.operator.reputation.slash.tier1",
	OPERATOR_REPUTATION_SLASH_TIER2: "ztd.v1.operator.reputation.slash.tier2",
	OPERATOR_REPUTATION_SLASH_TIER3: "ztd.v1.operator.reputation.slash.tier3",
	OPERATOR_REPUTATION_STAKE_RESOLUTION_CREATED: "ztd.v1.operator.reputation.stake.resolution.created",
	OPERATOR_REPUTATION_STATE_UPDATE_REQUESTED: "ztd.v1.operator.reputation.state.update.requested",
	OPERATOR_REPUTATION_STATE_UPDATED: "ztd.v1.operator.reputation.state.updated",
	OPERATOR_SHUTDOWN_ACKNOWLEDGED: "ztd.v1.operator.shutdown.acknowledged",
	OPERATOR_SHUTDOWN_REQUESTED: "ztd.v1.operator.shutdown.requested",
	OPERATOR_SLOT_INITIALIZATION_FAILED: "ztd.v1.operator.slot.initialization.failed",
	OPERATOR_STATUS_UPDATED_ACTIVE: "ztd.v1.operator.status.updated.active",
	OPERATOR_STATUS_UPDATED_OFFLINE: "ztd.v1.operator.status.updated.offline",
	OPERATOR_STATUS_UPDATED_STALE: "ztd.v1.operator.status.updated.stale",
	OPERATOR_STATUS_UPDATED_STOPPED: "ztd.v1.operator.status.updated.stopped",
	OPERATOR_STATUS_UPDATED_TERMINATED: "ztd.v1.operator.status.updated.terminated",
	OPERATOR_TERMINAL_APPROVAL_DENIED: "ztd.v1.operator.terminal.approval.denied",
	OPERATOR_TERMINAL_AUTH_STATE_CHANGED: "ztd.v1.operator.terminal.auth.state.changed",
	OPERATOR_UNBOUND: "ztd.v1.operator.unbound",
	PLATFORM_APPROVALS_CHANGED: "ztd.v1.platform.approvals.changed",
	PLATFORM_AUDIT_CHAIN_CHECKPOINTED: "ztd.v1.platform.audit.chain.checkpointed",
	PLATFORM_AUTH_INFO: "ztd.v1.platform.auth.info.updated",
	PLATFORM_AUTH_LOGIN_FAILED: "ztd.v1.platform.auth.login.failed",
	PLATFORM_AUTH_LOGIN_REQUESTED: "ztd.v1.platform.auth.login.requested",
	PLATFORM_AUTH_LOGIN_SUCCEEDED: "ztd.v1.platform.auth.login.succeeded",
	PLATFORM_AUTH_LOGOUT_FAILED: "ztd.v1.platform.auth.logout.failed",
	PLATFORM_AUTH_LOGOUT_REQUESTED: "ztd.v1.platform.auth.logout.requested",
	PLATFORM_AUTH_LOGOUT_SUCCEEDED: "ztd.v1.platform.auth.logout.succeeded",
	PLATFORM_AUTH_SESSION_EXPIRED: "ztd.v1.platform.auth.session.expired",
	PLATFORM_AUTH_SESSION_VALIDATION_FAILED: "ztd.v1.platform.auth.session.validation.failed",
	PLATFORM_AUTH_SESSION_VALIDATION_REQUESTED: "ztd.v1.platform.auth.session.validation.requested",
	PLATFORM_AUTH_SESSION_VALIDATION_SUCCEEDED: "ztd.v1.platform.auth.session.validation.succeeded",
	PLATFORM_AUTH_USER_AUTHENTICATED: "ztd.v1.platform.auth.user.authenticated",
	PLATFORM_AUTH_USER_UNAUTHENTICATED: "ztd.v1.platform.auth.user.unauthenticated",
	PLATFORM_CONSOLE_LOG_CONNECTED_CONFIRMED: "ztd.v1.platform.console.log.connected.confirmed",
	PLATFORM_CONSOLE_LOG_ENTRY_RECEIVED: "ztd.v1.platform.console.log.entry.received",
	PLATFORM_ENROLLMENT_BIND_CONSENSUS_REQUESTED: "ztd.v1.platform.enrollment.bind_consensus.requested",
	PLATFORM_ENROLLMENT_CREATE_REQUESTED: "ztd.v1.platform.enrollment.create.requested",
	PLATFORM_ENROLLMENT_CREATE_SESSION_REQUESTED: "ztd.v1.platform.enrollment.create_session.requested",
	PLATFORM_ENROLLMENT_DECIDE_REQUESTED: "ztd.v1.platform.enrollment.decide.requested",
	PLATFORM_ENROLLMENT_ISSUE_REQUESTED: "ztd.v1.platform.enrollment.issue.requested",
	PLATFORM_ENROLLMENT_PERSIST_POLICY_REQUESTED: "ztd.v1.platform.enrollment.persist_policy.requested",
	PLATFORM_ENROLLMENT_REVOKE_REQUESTED: "ztd.v1.platform.enrollment.revoke.requested",
	PLATFORM_ENROLLMENT_UNBIND_CONSENSUS_REQUESTED: "ztd.v1.platform.enrollment.unbind_consensus.requested",
	PLATFORM_EVALUATIONS_CHANGED: "ztd.v1.platform.evaluations.changed",
	PLATFORM_EXTERNAL_SERVICE_CONFIGURED: "ztd.v1.platform.external.service.configured",
	PLATFORM_NOTIFICATION: "ztd.v1.platform.notification.sent",
	PLATFORM_SSE_CONNECTION_CLOSED: "ztd.v1.platform.sse.connection.closed",
	PLATFORM_SSE_CONNECTION_ERROR: "ztd.v1.platform.sse.connection.error",
	PLATFORM_SSE_CONNECTION_ESTABLISHED: "ztd.v1.platform.sse.connection.established",
	PLATFORM_SSE_CONNECTION_FAILED: "ztd.v1.platform.sse.connection.failed",
	PLATFORM_SSE_CONNECTION_OPENED: "ztd.v1.platform.sse.connection.opened",
	PLATFORM_SSE_KEEPALIVE_SENT: "ztd.v1.platform.sse.keepalive.sent",
	PLATFORM_TELEMETRY_AUDIT_LOGGED: "ztd.v1.platform.telemetry.audit.logged",
	PLATFORM_TELEMETRY_ERROR_LOGGED: "ztd.v1.platform.telemetry.error.logged",
	PLATFORM_TELEMETRY_HEALTH_REPORTED: "ztd.v1.platform.telemetry.health.reported",
	PLATFORM_TELEMETRY_PERFORMANCE_RECORDED: "ztd.v1.platform.telemetry.performance.recorded",
	PLATFORM_USAGE_UPDATED: "ztd.v1.platform.usage.updated",
	PROVIDER_BOUNDARY_OBSERVATION_RECORDED: "ztd.v1.inference.provider.boundary.observation.recorded",
	PUBLIC_FEED_BATCH_ACKNOWLEDGED: "ztd.v1.public.feed.batch.acknowledged",
	PUBLIC_FEED_BATCH_EXPORTED: "ztd.v1.public.feed.batch.exported",
	PUBLIC_FEED_KEY_ROTATED: "ztd.v1.public.feed.key.rotated",
	PUBLIC_FEED_PROOF_PUBLISHED: "ztd.v1.public.feed.proof.published"
}), m = Object.freeze({
	AI_EVAL_ASSIGNMENT_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_ASSIGNMENT_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_CYCLE_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_CYCLE_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_HEARTBEAT: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_METRIC_AVAILABLE: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_MODEL_ROLE_INVOKED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_PROOF_AVAILABLE: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_PUBLICATION_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_STOP_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	AI_EVAL_TOOL_CALL_FANNED_OUT: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_EVAL_VERIFIER_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	AI_LLM_CHAT_FILTER_EVENT: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["cli"],
		persistence: "gateway.sse_store"
	}),
	APP_AGENT_STATUS_UPDATED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	APP_CASE_CREATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["cli", "operator"],
		persistence: "gateway.docstore"
	}),
	APP_CASE_DELETED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "gateway.docstore"
	}),
	APP_CASE_UPDATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "gateway.docstore"
	}),
	APP_DOCUMENT_DELETE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "operator"],
		persistence: "ephemeral",
		actionType: "DOCUMENT_DELETE",
		payload: "ztd.operator.v1.DocumentDeleteRequested"
	}),
	APP_DOCUMENT_UPDATE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "operator"],
		persistence: "ephemeral",
		actionType: "DOCUMENT_UPDATE",
		payload: "ztd.operator.v1.DocumentUpdateRequested"
	}),
	APP_INVESTIGATION_CREATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "gateway.docstore"
	}),
	APP_INVESTIGATION_UPDATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "gateway.docstore"
	}),
	APP_RUN_STATUS_UPDATED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	APP_TASK_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["local"],
		producers: ["cli"],
		persistence: "ephemeral"
	}),
	CONSENSUS_VOTE_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["local"],
		producers: ["gateway"],
		persistence: "gateway.audit_log"
	}),
	MODEL_PROVENANCE_ATTESTATION_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	OPERATOR_A2A_CALL_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "A2A_CALL",
		payload: "ztd.operator.v1.A2aCallRequested"
	}),
	OPERATOR_AUDIT_AI_RECORD_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_AUDIT_AI_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log",
		reserved: !0
	}),
	OPERATOR_AUDIT_COMMAND_RECORD_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_AUDIT_COMMAND_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_AUDIT_DIRECT_COMMAND_RECORD_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_AUDIT_DIRECT_COMMAND_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_AUDIT_DIRECT_COMMAND_RESULT_RECORD_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_AUDIT_DIRECT_COMMAND_RESULT_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log",
		reserved: !0
	}),
	OPERATOR_AUDIT_MCP_CALL_RECORD_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_AUDIT_MCP_CALL_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log",
		reserved: !0
	}),
	OPERATOR_AUDIT_USER_RECORD_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_AUDIT_USER_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log",
		reserved: !0
	}),
	OPERATOR_BOOTSTRAP_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_BOOTSTRAP_CONFIG_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_BOOTSTRAP_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_BOOTSTRAP_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_BOOTSTRAP_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_BOUND: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_APPROVAL_GRANTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_APPROVAL_PREPARING: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_APPROVAL_REJECTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_APPROVAL_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub", "sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_CANCEL_ACKNOWLEDGED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_COMMAND_CANCEL_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_COMMAND_CANCEL_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "CANCEL",
		payload: "ztd.operator.v1.CommandCancelRequested"
	}),
	OPERATOR_COMMAND_CANCELLED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub", "sse"],
		producers: ["cli", "operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_EXECUTION: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["cli", "operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub", "sse"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_OUTPUT_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "EXECUTE_BASH",
		payload: "ztd.operator.v1.CommandRequested"
	}),
	OPERATOR_COMMAND_RESULT: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["cli", "operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub", "sse"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_COMMAND_STATUS_UPDATED_CANCELLED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_COMMAND_STATUS_UPDATED_COMPLETED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_COMMAND_STATUS_UPDATED_FAILED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_COMMAND_STATUS_UPDATED_QUEUED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_COMMAND_STATUS_UPDATED_RUNNING: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["cli", "operator"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_CONTEXT_CHANGED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_DEPLOY_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_DEPLOY_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_DEPLOY_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "OPERATOR_DEPLOY",
		payload: "ztd.operator.v1.OperatorDeployRequested"
	}),
	OPERATOR_DEVICE_REGISTERED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_EVAL_ANSWER_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "EVAL_ANSWER",
		payload: "ztd.operator.v1.EvalAnswerRequested"
	}),
	OPERATOR_EVAL_WORKSPACE_SEED_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_EVAL_WORKSPACE_SEED_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_EVAL_WORKSPACE_SEED_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli"],
		persistence: "ephemeral",
		actionType: "EVAL_WORKSPACE_SEED",
		payload: "ztd.operator.v1.EvaluationWorkspaceSeedRequested"
	}),
	OPERATOR_FIELD_READ_ACCESS_DENIED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FIELD_READ_ACCESS_GRANTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FIELD_READ_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway", "operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_DIFF_FETCH_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_DIFF_FETCH_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_DIFF_FETCH_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILE_DIFF_FETCH_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed", "pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		actionType: "FETCH_FILE_DIFF",
		payload: "ztd.operator.v1.FetchFileDiffRequested"
	}),
	OPERATOR_FILE_DIFF_FETCH_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_EDIT_APPROVAL_FEEDBACK: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILE_EDIT_APPROVAL_GRANTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_EDIT_APPROVAL_REJECTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_EDIT_APPROVAL_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub", "sse"],
		producers: ["cli", "gateway"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_EDIT_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["cli", "operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_EDIT_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_EDIT_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "FILE_EDIT",
		payload: "ztd.operator.v1.FileEditRequested"
	}),
	OPERATOR_FILE_EDIT_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_EDIT_TIMEOUT: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILE_HISTORY_FETCH_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_HISTORY_FETCH_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_HISTORY_FETCH_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILE_HISTORY_FETCH_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed", "pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		actionType: "FETCH_FILE_HISTORY",
		payload: "ztd.operator.v1.FetchFileHistoryRequested"
	}),
	OPERATOR_FILE_HISTORY_FETCH_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILE_RESTORE_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILE_RESTORE_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILE_RESTORE_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILE_RESTORE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed", "pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		actionType: "RESTORE_FILE",
		payload: "ztd.operator.v1.RestoreFileRequested"
	}),
	OPERATOR_FILESYSTEM_GREP_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILESYSTEM_GREP_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILESYSTEM_GREP_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILESYSTEM_GREP_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed", "pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		actionType: "FS_GREP",
		payload: "ztd.operator.v1.FsGrepRequested"
	}),
	OPERATOR_FILESYSTEM_GREP_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILESYSTEM_LIST_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILESYSTEM_LIST_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILESYSTEM_LIST_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILESYSTEM_LIST_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed", "pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		actionType: "FS_LIST",
		payload: "ztd.operator.v1.FsListRequested"
	}),
	OPERATOR_FILESYSTEM_LIST_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILESYSTEM_READ_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILESYSTEM_READ_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_FILESYSTEM_READ_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_FILESYSTEM_READ_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed", "pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		actionType: "FS_READ",
		payload: "ztd.operator.v1.FsReadRequested"
	}),
	OPERATOR_FILESYSTEM_READ_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_HEARTBEAT_MISSED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "gateway.operator_docs",
		reserved: !0
	}),
	OPERATOR_HEARTBEAT_RECEIVED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	OPERATOR_HEARTBEAT_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "gateway.operator_docs",
		actionType: "HEARTBEAT",
		payload: "ztd.operator.v1.HeartbeatRequested"
	}),
	OPERATOR_HEARTBEAT_SENT: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "gateway.operator_docs"
	}),
	OPERATOR_HISTORY_FETCH_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_HISTORY_FETCH_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_HISTORY_FETCH_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_HISTORY_FETCH_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed", "pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		actionType: "FETCH_HISTORY",
		payload: "ztd.operator.v1.FetchHistoryRequested"
	}),
	OPERATOR_INFERENCE_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_INFERENCE_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_INFERENCE_PROGRESS_UPDATED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_INFERENCE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "INFERENCE",
		payload: "ztd.operator.v1.InferenceRequested",
		reserved: !0
	}),
	OPERATOR_INTENT_APPROVAL_GRANTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_INTENT_APPROVAL_REJECTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_INTENT_APPROVAL_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub", "sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	OPERATOR_INTENT_DENIED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_INTENT_GRANTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_INTENT_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	OPERATOR_INTENT_REVOKE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	OPERATOR_INTENT_REVOKED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_LLAMA_CPP_MODEL_STAGE_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_LLAMA_CPP_MODEL_STAGE_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_LLAMA_CPP_MODEL_STAGE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli"],
		persistence: "ephemeral",
		actionType: "LLAMACPP_MODEL_STAGE",
		payload: "ztd.operator.v1.LlamaCppModelStageRequested",
		reserved: !0
	}),
	OPERATOR_LOGS_FETCH_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_LOGS_FETCH_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_LOGS_FETCH_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_LOGS_FETCH_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed", "pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		actionType: "FETCH_LOGS",
		payload: "ztd.operator.v1.FetchLogsRequested"
	}),
	OPERATOR_MCP_CALL_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "MCP_CALL",
		payload: "ztd.operator.v1.McpCallRequested"
	}),
	OPERATOR_MCP_PROMPT_GET_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["mcp"],
		persistence: "ephemeral",
		actionType: "MCP_PROMPT_GET",
		payload: "ztd.operator.v1.McpPromptGetRequested"
	}),
	OPERATOR_MCP_PROMPT_LIST_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["mcp"],
		persistence: "ephemeral",
		actionType: "MCP_PROMPT_LIST",
		payload: "ztd.operator.v1.McpPromptListRequested"
	}),
	OPERATOR_MCP_RESOURCE_LIST_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["mcp"],
		persistence: "ephemeral",
		actionType: "MCP_RESOURCE_LIST",
		payload: "ztd.operator.v1.McpResourceListRequested"
	}),
	OPERATOR_MCP_RESOURCE_READ_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["mcp"],
		persistence: "ephemeral",
		actionType: "MCP_RESOURCE_READ",
		payload: "ztd.operator.v1.McpResourceReadRequested"
	}),
	OPERATOR_MODEL_PROVENANCE_OBSERVATION_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_MODEL_PROVENANCE_OBSERVATION_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "MODEL_PROVENANCE_OBSERVATION",
		payload: "ztd.eval.v1.ModelProvenanceObservationCommand",
		reserved: !0
	}),
	OPERATOR_NETWORK_PING_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_NETWORK_PING_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_NETWORK_PING_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_NETWORK_PING_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_NETWORK_PORT_CHECK_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_NETWORK_PORT_CHECK_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_NETWORK_PORT_CHECK_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_NETWORK_PORT_CHECK_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "PORT_CHECK",
		payload: "ztd.operator.v1.CheckPortRequested"
	}),
	OPERATOR_NETWORK_PORT_CHECK_STARTED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_NOTARY_APPROVAL_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["pubsub"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_NOTARY_TRANSACTION_EXPIRED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_COPY_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_COPY_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_COPY_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "OLLAMA_MODEL_COPY",
		payload: "ztd.operator.v1.OllamaModelCopyRequested",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_INVENTORY_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_INVENTORY_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_INVENTORY_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "OLLAMA_MODEL_INVENTORY",
		payload: "ztd.operator.v1.OllamaModelInventoryRequested",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_PULL_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_PULL_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_PULL_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "OLLAMA_MODEL_PULL",
		payload: "ztd.operator.v1.OllamaModelPullRequested",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_RELEASE_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_RELEASE_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_RELEASE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "OLLAMA_MODEL_RELEASE",
		payload: "ztd.operator.v1.OllamaModelReleaseRequested",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_RESIDENCY_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_RESIDENCY_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_OLLAMA_MODEL_RESIDENCY_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "OLLAMA_MODEL_RESIDENCY",
		payload: "ztd.operator.v1.OllamaModelResidencyRequested",
		reserved: !0
	}),
	OPERATOR_PANEL_LIST_UPDATED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_PROVIDER_BOUNDARY_OBSERVATION_COMPLETED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_PROVIDER_BOUNDARY_OBSERVATION_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "PROVIDER_BOUNDARY_OBSERVATION",
		payload: "ztd.eval.v1.ProviderBoundaryObservationCommand",
		reserved: !0
	}),
	OPERATOR_RECEIPT_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["pubsub"],
		producers: ["gateway", "operator"],
		persistence: "operator.audit_log"
	}),
	OPERATOR_REPUTATION_COMMITMENT_CREATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_REPUTATION_COMMITMENT_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_REPUTATION_COMMITMENT_VERIFIED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_REPUTATION_SLASH_TIER1: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_REPUTATION_SLASH_TIER2: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_REPUTATION_SLASH_TIER3: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_REPUTATION_STAKE_RESOLUTION_CREATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_REPUTATION_STATE_UPDATE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "DOCUMENT_UPDATE",
		payload: "ztd.operator.v1.DocumentUpdateRequested",
		reserved: !0
	}),
	OPERATOR_REPUTATION_STATE_UPDATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_SHUTDOWN_ACKNOWLEDGED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_SHUTDOWN_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "mcp"],
		persistence: "ephemeral",
		actionType: "SHUTDOWN",
		payload: "ztd.operator.v1.ShutdownRequested"
	}),
	OPERATOR_SLOT_INITIALIZATION_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral",
		reserved: !0
	}),
	OPERATOR_STATUS_UPDATED_ACTIVE: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	OPERATOR_STATUS_UPDATED_OFFLINE: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	OPERATOR_STATUS_UPDATED_STALE: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	OPERATOR_STATUS_UPDATED_STOPPED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	OPERATOR_STATUS_UPDATED_TERMINATED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	OPERATOR_TERMINAL_APPROVAL_DENIED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_TERMINAL_AUTH_STATE_CHANGED: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	OPERATOR_UNBOUND: Object.freeze({
		kind: "outcome",
		transport: ["pubsub"],
		producers: ["operator"],
		persistence: "ephemeral"
	}),
	PLATFORM_APPROVALS_CHANGED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	PLATFORM_AUDIT_CHAIN_CHECKPOINTED: Object.freeze({
		kind: "fact",
		transport: ["local"],
		producers: ["gateway"],
		persistence: "operator.audit_log",
		reserved: !0
	}),
	PLATFORM_AUTH_INFO: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["cli", "gateway"],
		persistence: "ephemeral"
	}),
	PLATFORM_AUTH_LOGIN_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_LOGIN_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_LOGIN_SUCCEEDED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_LOGOUT_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_LOGOUT_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_LOGOUT_SUCCEEDED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_SESSION_EXPIRED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_SESSION_VALIDATION_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_SESSION_VALIDATION_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_SESSION_VALIDATION_SUCCEEDED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_USER_AUTHENTICATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_AUTH_USER_UNAUTHENTICATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_CONSOLE_LOG_CONNECTED_CONFIRMED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	PLATFORM_CONSOLE_LOG_ENTRY_RECEIVED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	PLATFORM_ENROLLMENT_BIND_CONSENSUS_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: [
			"cli",
			"gateway",
			"operator"
		],
		persistence: "gateway.docstore",
		actionType: "PLATFORM_ENROLLMENT_BIND_CONSENSUS",
		payload: "ztd.common.v1.PlatformEnrollmentGovernancePayload"
	}),
	PLATFORM_ENROLLMENT_CREATE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: [
			"cli",
			"gateway",
			"operator"
		],
		persistence: "gateway.docstore",
		actionType: "PLATFORM_ENROLLMENT_CREATE",
		payload: "ztd.common.v1.PlatformEnrollmentGovernancePayload"
	}),
	PLATFORM_ENROLLMENT_CREATE_SESSION_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: [
			"cli",
			"gateway",
			"operator"
		],
		persistence: "gateway.docstore",
		actionType: "PLATFORM_ENROLLMENT_CREATE_SESSION",
		payload: "ztd.common.v1.PlatformEnrollmentGovernancePayload"
	}),
	PLATFORM_ENROLLMENT_DECIDE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: [
			"cli",
			"gateway",
			"operator"
		],
		persistence: "gateway.docstore",
		actionType: "PLATFORM_ENROLLMENT_DECIDE",
		payload: "ztd.common.v1.PlatformEnrollmentGovernancePayload"
	}),
	PLATFORM_ENROLLMENT_ISSUE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: [
			"cli",
			"gateway",
			"operator"
		],
		persistence: "gateway.docstore",
		actionType: "PLATFORM_ENROLLMENT_ISSUE",
		payload: "ztd.common.v1.PlatformEnrollmentGovernancePayload"
	}),
	PLATFORM_ENROLLMENT_PERSIST_POLICY_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: [
			"cli",
			"gateway",
			"operator"
		],
		persistence: "gateway.docstore",
		actionType: "PLATFORM_ENROLLMENT_PERSIST_POLICY",
		payload: "ztd.common.v1.PlatformEnrollmentGovernancePayload"
	}),
	PLATFORM_ENROLLMENT_REVOKE_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: [
			"cli",
			"gateway",
			"operator"
		],
		persistence: "gateway.docstore",
		actionType: "PLATFORM_ENROLLMENT_REVOKE",
		payload: "ztd.common.v1.PlatformEnrollmentGovernancePayload"
	}),
	PLATFORM_ENROLLMENT_UNBIND_CONSENSUS_REQUESTED: Object.freeze({
		kind: "request",
		transport: ["governed"],
		producers: ["cli", "gateway"],
		persistence: "gateway.docstore",
		actionType: "PLATFORM_ENROLLMENT_UNBIND_CONSENSUS",
		payload: "ztd.common.v1.PlatformEnrollmentGovernancePayload"
	}),
	PLATFORM_EVALUATIONS_CHANGED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	PLATFORM_EXTERNAL_SERVICE_CONFIGURED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_NOTIFICATION: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["cli", "gateway"],
		persistence: "ephemeral"
	}),
	PLATFORM_SSE_CONNECTION_CLOSED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	PLATFORM_SSE_CONNECTION_ERROR: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	PLATFORM_SSE_CONNECTION_ESTABLISHED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	PLATFORM_SSE_CONNECTION_FAILED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	PLATFORM_SSE_CONNECTION_OPENED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "gateway.sse_store"
	}),
	PLATFORM_SSE_KEEPALIVE_SENT: Object.freeze({
		kind: "stream",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	PLATFORM_TELEMETRY_AUDIT_LOGGED: Object.freeze({
		kind: "outcome",
		transport: ["local"],
		producers: ["gateway"],
		persistence: "operator.audit_log",
		reserved: !0
	}),
	PLATFORM_TELEMETRY_ERROR_LOGGED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_TELEMETRY_HEALTH_REPORTED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_TELEMETRY_PERFORMANCE_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PLATFORM_USAGE_UPDATED: Object.freeze({
		kind: "outcome",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral",
		reserved: !0
	}),
	PROVIDER_BOUNDARY_OBSERVATION_RECORDED: Object.freeze({
		kind: "fact",
		transport: ["sse"],
		producers: ["gateway"],
		persistence: "ephemeral"
	}),
	PUBLIC_FEED_BATCH_ACKNOWLEDGED: Object.freeze({
		kind: "outcome",
		transport: ["local"],
		producers: ["gateway"],
		persistence: "gateway.audit_log",
		reserved: !0
	}),
	PUBLIC_FEED_BATCH_EXPORTED: Object.freeze({
		kind: "outcome",
		transport: ["local"],
		producers: ["gateway"],
		persistence: "gateway.audit_log",
		reserved: !0
	}),
	PUBLIC_FEED_KEY_ROTATED: Object.freeze({
		kind: "outcome",
		transport: ["local"],
		producers: ["gateway"],
		persistence: "gateway.audit_log",
		reserved: !0
	}),
	PUBLIC_FEED_PROOF_PUBLISHED: Object.freeze({
		kind: "outcome",
		transport: ["local"],
		producers: ["gateway"],
		persistence: "gateway.audit_log",
		reserved: !0
	})
}), 
// src/lib/sse.ts
h = new Set(Object.keys(m).filter((e) => m[e].persistence === "ephemeral").map((e) => p[e]));
function g(e) {
	return e && typeof e == "object" && !Array.isArray(e) ? e : null;
}
function _(e, t = "") {
	let n;
	try {
		n = g(JSON.parse(e));
	} catch {
		return null;
	}
	if (!n) return null;
	let r = n;
	if (typeof n.event == "string") try {
		r = g(JSON.parse(n.event));
	} catch {
		return null;
	}
	else g(n.event) && (r = g(n.event));
	if (!r || typeof r.type != "string" || !r.type) return null;
	let i = 0;
	if (!h.has(r.type)) {
		let e = parseInt(t, 10);
		Number.isNaN(e) ? typeof n.id == "number" && (i = n.id) : i = e;
	}
	let a = g(r.data) ?? {}, o = typeof r.timestamp == "string" ? r.timestamp : typeof a.timestamp == "string" ? a.timestamp : (/* @__PURE__ */ new Date()).toISOString();
	return {
		id: i,
		type: r.type,
		timestamp: o,
		data: a
	};
}
var v = 1e4, y = 3e4, b = 1e3;
function x(e, t = Math.random()) {
	return Math.min(y, 1e3 * 2 ** e) + t * 500;
}
var S = class {
	source = null;
	attempt = 0;
	lastId = 0;
	seen = /* @__PURE__ */ new Set();
	retryTimer = null;
	openTimer = null;
	stopped = !0;
	opts;
	constructor(e) {
		this.opts = e;
	}
	start() {
		this.stopped = !1, this.connect();
	}
	stop() {
		this.stopped = !0, this.clearTimers(), this.source?.close(), this.source = null, this.opts.onState("closed");
	}
	nudge() {
		!this.stopped && !this.source && (this.clearTimers(), this.connect());
	}
	clearTimers() {
		this.retryTimer && clearTimeout(this.retryTimer), this.openTimer && clearTimeout(this.openTimer), this.retryTimer = null, this.openTimer = null;
	}
	connect() {
		if (this.stopped || this.source) return;
		this.opts.onState("connecting");
		let e = i(`${f.sseStream}?since_id=${this.lastId}`, this.opts.baseUrl ?? r), t = (this.opts.createSource ?? ((e) => new EventSource(e, { withCredentials: !0 })))(e);
		this.source = t, this.openTimer = setTimeout(() => this.fail(), v), t.onopen = () => {
			this.openTimer && clearTimeout(this.openTimer), this.openTimer = null, this.attempt = 0, this.opts.onState("open");
		}, t.onerror = () => this.fail(), t.onmessage = (e) => this.handle(e.data, e.lastEventId);
	}
	fail() {
		this.clearTimers();
		let e = this.source;
		if (this.source = null, e && (e.onopen = null, e.onerror = null, e.onmessage = null, e.close()), this.stopped) return;
		this.opts.onState("closed");
		let t = x(this.attempt);
		this.attempt++, this.retryTimer = setTimeout(() => {
			this.retryTimer = null, this.connect();
		}, t);
	}
	handle(e, t) {
		let n = _(e, t);
		if (n) {
			if (n.id) {
				if (this.seen.has(n.id)) return;
				if (this.seen.add(n.id), this.seen.size > b) {
					let e = this.seen.values().next().value;
					e !== void 0 && this.seen.delete(e);
				}
				n.id > this.lastId && (this.lastId = n.id);
			}
			this.opts.onEvent(n);
		}
	}
};
// src/lib/webauthn.ts
function C(e) {
	let t = e.replace(/-/g, "+").replace(/_/g, "/"), n = t.length % 4 == 0 ? "" : "=".repeat(4 - t.length % 4), r = atob(t + n), i = new Uint8Array(r.length);
	for (let e = 0; e < r.length; e++) i[e] = r.charCodeAt(e);
	return i.buffer;
}
function w(e) {
	let t = new Uint8Array(e), n = "";
	for (let e = 0; e < t.length; e++) n += String.fromCharCode(t[e]);
	return btoa(n).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}
function T(e) {
	return e?.map((e) => ({
		...e,
		id: C(e.id)
	}));
}
function E(e) {
	return {
		...e,
		challenge: C(e.challenge),
		user: {
			...e.user,
			id: C(e.user.id)
		},
		excludeCredentials: T(e.excludeCredentials)
	};
}
function D(e) {
	return {
		...e,
		challenge: C(e.challenge),
		allowCredentials: T(e.allowCredentials)
	};
}
function O(e) {
	let t = e.response;
	return {
		id: e.id,
		rawId: w(e.rawId),
		clientDataJSON: w(t.clientDataJSON),
		attestationObject: w(t.attestationObject),
		transports: typeof t.getTransports == "function" ? t.getTransports() : []
	};
}
function k(e) {
	let t = e.response;
	return {
		id: e.id,
		rawId: w(e.rawId),
		clientDataJSON: w(t.clientDataJSON),
		authenticatorData: w(t.authenticatorData),
		signature: w(t.signature),
		userHandle: t.userHandle ? w(t.userHandle) : null
	};
}
function A() {
	return typeof window < "u" && !!window.PublicKeyCredential && !!navigator.credentials;
}
async function j(e) {
	let t = await navigator.credentials.create({ publicKey: e });
	if (!t) throw Error("Passkey creation was cancelled.");
	return t;
}
async function M(e) {
	let t = await navigator.credentials.get({ publicKey: e });
	if (!t) throw Error("Passkey prompt was cancelled.");
	return t;
}
var N = class extends Error {
	constructor() {
		super("No passkey is registered for this user ID. Enroll one from the CLI with `ztd auth enroll user`."), this.name = "NeedsSetupError";
	}
};
async function P(e, t) {
	let n = await o.post(f.consoleRegisterChallenge, {
		user_name: e,
		cli_session_id: "browser"
	}, {
		sessionBound: !1,
		baseUrl: t
	});
	if (!n.success || !n.user_id) throw Error(n.error || "Registration challenge failed.");
	let r = await j(E(n.options.publicKey)), i = await o.post(f.consoleRegisterVerify, {
		user_id: n.user_id,
		cli_session_id: "browser",
		attestation_response: O(r)
	}, {
		sessionBound: !1,
		baseUrl: t
	});
	if (!i.success) throw Error(i.error || "Registration failed.");
}
async function F(e, t) {
	let n = await o.post(f.consoleAuthenticateChallenge, { user_id: e }, {
		sessionBound: !1,
		baseUrl: t
	});
	if (!n.success) throw n.needs_setup ? new N() : Error(n.error || "Sign-in challenge failed.");
	let r = await M(D(n.options.publicKey)), i = await o.post(f.consoleAuthenticateVerify, {
		user_id: e,
		assertion_response: k(r)
	}, {
		sessionBound: !1,
		baseUrl: t
	});
	if (!i.success) throw Error(i.error || "Sign-in failed.");
}
function I(t) {
	return t instanceof e ? t.status === 410 ? "This enrollment link has expired. Generate a new one with `ztd auth enroll user`." : t.status === 409 ? "This enrollment link has already been used." : t.status === 401 ? "This enrollment link is invalid." : null : null;
}
async function L(e, t) {
	try {
		let n = await o.post(f.enrollmentRegisterChallenge, { enrollment_token: e }, {
			sessionBound: !1,
			baseUrl: t
		});
		if (!n.success) throw Error(n.error || "Enrollment challenge failed.");
		let r = await j(E(n.options.publicKey)), i = await o.post(f.enrollmentRegisterVerify, {
			enrollment_token: e,
			attestation_response: O(r)
		}, {
			sessionBound: !1,
			baseUrl: t
		});
		if (!i.success) throw Error(i.error || "Enrollment failed.");
	} catch (e) {
		let t = I(e);
		throw t ? Error(t, { cause: e }) : e;
	}
}
async function R(t, n, r) {
	let i = await M(D((await o.get(f.approvalChallenge(t), { baseUrl: r })).publicKey));
	n?.();
	try {
		return await o.post(f.approvalVerify(t), k(i), { baseUrl: r }), {
			ok: !0,
			status: 200,
			message: "Transaction approved. Execution resumed."
		};
	} catch (t) {
		if (t instanceof e) {
			let e = t.status === 404 ? "This transaction is missing or has expired." : t.message;
			return {
				ok: !1,
				status: t.status,
				message: e
			};
		}
		throw t;
	}
}
function z(t = {}) {
	let r = (
	// src/sdk/client.ts
	function(e) {
		let t = (e ?? "").trim().replace(/\/+$/, ""), n;
		if (!t) return "";
		try {
			n = new URL(t);
		} catch {
			throw Error(`Invalid ztd Gateway baseUrl: ${t}`);
		}
		if (n.protocol !== "https:" && n.protocol !== "http:") throw Error(`Gateway baseUrl must use https or http: ${t}`);
		if (n.username || n.password) throw Error("Gateway baseUrl must not include credentials");
		return n.origin;
	})(t.baseUrl), i = { baseUrl: r }, a = {
		baseUrl: r,
		sessionBound: !1
	};
	async function s() {
		try {
			let e = await o.get(f.usersMe, a);
			return e && typeof e == "object" && "user" in e && e.user ? e.user : e ?? null;
		} catch (t) {
			if (t instanceof e && t.status === 401) return null;
			throw t;
		}
	}
	return {
		baseUrl: r,
		webAuthnSupported: A(),
		onUnauthorized: n,
		health: () => o.get(f.health, a),
		bootstrapStatus: () => o.get(f.bootstrapStatus, a),
		me: s,
		session: async function() {
			try {
				let e = await o.get(f.sessionsMe, a);
				return e && typeof e == "object" && "session" in e && e.session ? e.session : e ?? null;
			} catch (t) {
				if (t instanceof e && t.status === 401) return null;
				throw t;
			}
		},
		async registerBootstrap(e) {
			return await P(e, r), s();
		},
		async signIn(e) {
			return await F(e, r), s();
		},
		async enroll(e) {
			return await L(e, r), s();
		},
		async logout() {
			await o.post(f.logout, {}, a);
		},
		async operators() {
			let e = await o.get(f.operators, i);
			return Array.isArray(e) ? e : Array.isArray(e?.operators) ? e.operators : [];
		},
		async bindOperators(e) {
			await o.post(f.operatorsBind, { operator_ids: e }, i);
		},
		async unbindOperators(e) {
			await o.post(f.operatorsUnbind, { operator_ids: e }, i);
		},
		async approvals() {
			let e = await o.get(f.approvals, i);
			return Array.isArray(e) ? e : Array.isArray(e?.transactions) ? e.transactions : Array.isArray(e?.pending) ? e.pending : Array.isArray(e?.approvals) ? e.approvals : [];
		},
		approve: (e, t) => R(e, t, r),
		async deny(e) {
			await o.post(f.approvalsRespond, {
				approval_id: e,
				approved: !1
			}, i);
		},
		auditSummary: () => o.get(f.auditSummary, i),
		auditEvents(e = {}) {
			let t = new URLSearchParams();
			e.limit !== void 0 && t.set("limit", String(e.limit)), e.offset !== void 0 && t.set("offset", String(e.offset)), e.operatorSessionId && t.set("operator_session_id", e.operatorSessionId), e.actingAppId && t.set("acting_app_id", e.actingAppId);
			let n = t.toString();
			return o.get(n ? `${f.auditEvents}?${n}` : f.auditEvents, i);
		},
		auditConsensusVotes(e) {
			let t = e.trim();
			return t ? o.get(`${f.auditConsensusVotes}?tx_id=${encodeURIComponent(t)}`, i) : Promise.reject(/* @__PURE__ */ Error("txId is required for auditConsensusVotes"));
		},
		auditVerify(e) {
			let t = e === void 0 ? "" : `?from_seq=${encodeURIComponent(String(e))}`;
			return o.get(`${f.auditVerify}${t}`, i);
		},
		stream(e, t) {
			let n = new S({
				baseUrl: r,
				onEvent: e,
				onState: t ?? (() => {})
			});
			return n.start(), n;
		}
	};
}
export { e as ApiError, S as GatewayStream, l as applyOperatorHeartbeat, z as createZtdClient, u as nextStaleAt, c as operatorStatusAt, s as parseOperatorHeartbeat, A as webAuthnAvailable };
