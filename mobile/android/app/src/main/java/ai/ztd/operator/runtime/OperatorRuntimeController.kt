// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ai.ztd.operator.runtime

import ai.ztd.operator.BuildConfig
import ai.ztd.operator.security.AndroidKeystoreKeyring
import ai.ztd.operator.security.DeviceIdentityStore
import android.content.Context
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.withContext
import ztdmobile.Config
import ztdmobile.EventListener
import ztdmobile.Operator
import ztdmobile.Ztdmobile

data class OperatorLogLine(
    val id: Long,
    val timestampMs: Long,
    val level: String,
    val component: String,
    val message: String
)

data class PendingStartSecrets(
    val deviceLinkKey: String,
    val trustBundlePem: ByteArray?
)

data class OperatorRuntimeSnapshot(
    val state: String = "stopped",
    val operatorId: String = "",
    val sessionId: String = "",
    val actuatorKeyHex: String = "",
    val detail: String = "",
    val networkStatus: String = "unknown",
    val thermalStatus: String = "normal",
    val lastError: String? = null,
    val logs: List<OperatorLogLine> = emptyList(),
    val auditSummary: AuditSummaryModel? = null
) {
    val isRunning: Boolean
        get() = state !in setOf("stopped", "failed")
}

/**
 * Process-scoped owner of the embedded ztdmobile.Operator instance, shared
 * between OperatorForegroundService and the Jetpack Compose UI.
 */
object OperatorRuntimeController {
    private const val MAX_LOG_LINES = 200

    private val lock = Any()
    private val logSeq = AtomicLong(0L)
    private var activeOperator: Operator? = null
    private var pendingSecrets: PendingStartSecrets? = null

    private val _snapshot = MutableStateFlow(OperatorRuntimeSnapshot())
    val snapshot: StateFlow<OperatorRuntimeSnapshot> = _snapshot.asStateFlow()

    /**
     * Stages one-time enrollment secrets in process memory so they never cross
     * Android Binder IPC in Intent extras.
     */
    fun stageStartSecrets(deviceLinkKey: String, trustBundlePem: ByteArray?) {
        synchronized(lock) {
            pendingSecrets = PendingStartSecrets(
                deviceLinkKey = deviceLinkKey,
                trustBundlePem = trustBundlePem?.copyOf()
            )
        }
    }

    fun consumeStartSecrets(): PendingStartSecrets? = synchronized(lock) {
        val current = pendingSecrets
        pendingSecrets = null
        current
    }

    fun isActive(): Boolean = synchronized(lock) { activeOperator != null }

    suspend fun startOperator(
        context: Context,
        settings: OperatorSettings,
        deviceLinkKey: String,
        trustBundlePem: ByteArray?
    ): Result<Unit> = withContext(Dispatchers.IO) {
        val appCtx = context.applicationContext
        val storage = WorkspaceAndModelManager(appCtx)
        storage.ensureDirectories()

        val identityStore = DeviceIdentityStore(appCtx)
        val keyring = AndroidKeystoreKeyring(appCtx)

        val bundledBin = storage.bundledLlamaServerBin()
        if (settings.enableInference && settings.llamaCppManaged && bundledBin.isNullOrEmpty()) {
            val msg = "Bundled libllama_server.so not found; run make mobile-android-llamacpp or switch to External Loopback mode"
            _snapshot.update { it.copy(state = "failed", lastError = msg) }
            return@withContext Result.failure(IllegalStateException(msg))
        }

        val goConfig = Config().apply {
            gatewayEndpoint = settings.gatewayEndpoint.trim()
            gatewayHTTPSPort = settings.gatewayHttpsPort.toLong()
            this.deviceLinkKey = deviceLinkKey.trim()
            if (trustBundlePem != null && trustBundlePem.isNotEmpty()) {
                this.trustBundlePEM = trustBundlePem.copyOf()
            }
            runtimeDir = storage.runtimeDir.absolutePath
            workspaceDir = storage.workspaceDir.absolutePath
            deviceID = identityStore.deviceId()
            deviceName = settings.deviceName.trim().ifEmpty { identityStore.defaultDeviceName() }
            enableData = settings.enableData
            enableInference = settings.enableInference
            llamaCppManaged = settings.enableInference && settings.llamaCppManaged
            if (settings.enableInference) {
                llamaCppModelRoot = storage.modelsDir.absolutePath
                llamaCppKeepAlive = settings.llamaCppKeepAlive.ifBlank { "0" }
                if (settings.llamaCppManaged) {
                    llamaCppServerBin = bundledBin.orEmpty()
                    llamaCppPort = settings.llamaCppPort.toLong()
                    llamaCppCtxSize = settings.llamaCppCtxSize.toLong()
                    llamaCppGPULayers = settings.llamaCppGpuLayers.trim()
                    llamaCppParallel = settings.llamaCppParallel.toLong()
                    llamaCppModelsMax = 1L
                } else {
                    llamaCppEndpoint = settings.llamaCppEndpoint.trim()
                }
            }
            heartbeatIntervalMs = 30_000L
            logLevel = settings.logLevel.ifBlank { "info" }
            appVersion = BuildConfig.VERSION_NAME
        }

        val listener = object : EventListener {
            override fun onStateChange(
                state: String?,
                operatorID: String?,
                sessionID: String?,
                detail: String?
            ) {
                _snapshot.update { cur ->
                    cur.copy(
                        state = state.orEmpty().ifEmpty { cur.state },
                        operatorId = operatorID.orEmpty().ifEmpty { cur.operatorId },
                        sessionId = sessionID.orEmpty().ifEmpty { cur.sessionId },
                        detail = detail.orEmpty(),
                        lastError = if (state == "failed" && !detail.isNullOrBlank()) detail else if (state == "active") null else cur.lastError
                    )
                }
            }

            override fun onLog(level: String?, component: String?, message: String?) {
                val entry = OperatorLogLine(
                    id = logSeq.incrementAndGet(),
                    timestampMs = System.currentTimeMillis(),
                    level = level.orEmpty().ifEmpty { "info" },
                    component = component.orEmpty(),
                    message = message.orEmpty()
                )
                _snapshot.update { cur ->
                    val nextLogs = (cur.logs + entry).takeLast(MAX_LOG_LINES)
                    cur.copy(logs = nextLogs)
                }
            }
        }

        if (synchronized(lock) { activeOperator != null }) {
            return@withContext Result.failure(IllegalStateException("operator is already running"))
        }

        var op: Operator? = null
        try {
            val created = Ztdmobile.newOperator(goConfig, keyring, listener)
            synchronized(lock) {
                if (activeOperator != null) {
                    return@withContext Result.failure(IllegalStateException("operator is already running"))
                }
                activeOperator = created
                op = created
            }
            _snapshot.update { it.copy(state = "starting", lastError = null) }
            created.start()
            _snapshot.update {
                it.copy(
                    operatorId = created.operatorID(),
                    sessionId = created.sessionID(),
                    actuatorKeyHex = created.actuatorPublicKeyHex()
                )
            }
            Result.success(Unit)
        } catch (e: Exception) {
            val failedOp = op
            if (failedOp != null) {
                runCatching { failedOp.stop() }
                synchronized(lock) {
                    if (activeOperator === failedOp) {
                        activeOperator = null
                    }
                }
            }
            _snapshot.update {
                it.copy(
                    state = "failed",
                    lastError = e.message ?: e.javaClass.simpleName
                )
            }
            Result.failure(e)
        }
    }

    suspend fun stopOperator(): Result<Unit> = withContext(Dispatchers.IO) {
        val op = synchronized(lock) {
            val current = activeOperator
            activeOperator = null
            current
        } ?: return@withContext Result.success(Unit)

        return@withContext try {
            op.stop()
            _snapshot.update { it.copy(state = "stopped", detail = "") }
            Result.success(Unit)
        } catch (e: Exception) {
            _snapshot.update { it.copy(state = "stopped", lastError = e.message) }
            Result.failure(e)
        }
    }

    suspend fun refreshAuditSummary(maxEvents: Int = 50): Result<AuditSummaryModel> = withContext(Dispatchers.IO) {
        val op = synchronized(lock) { activeOperator }
            ?: return@withContext Result.failure(IllegalStateException("operator is not running"))
        return@withContext try {
            val raw = op.auditSummaryJSON(maxEvents.toLong())
            val parsed = MobileJsonParsers.parseAuditSummary(raw)
            _snapshot.update { it.copy(auditSummary = parsed) }
            Result.success(parsed)
        } catch (e: Exception) {
            Result.failure(e)
        }
    }

    fun updateNetworkStatus(status: String) {
        _snapshot.update { it.copy(networkStatus = status) }
    }

    fun updateThermalStatus(status: String) {
        _snapshot.update { it.copy(thermalStatus = status) }
    }
}
