// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ai.ztd.operator.runtime

import android.content.Context
import org.json.JSONArray
import org.json.JSONObject

/**
 * Non-secret user configuration persisted in app-private SharedPreferences.
 * Device Link Keys are intentionally NOT persisted here.
 */
data class OperatorSettings(
    val gatewayEndpoint: String = "",
    val gatewayHttpsPort: Int = 8443,
    val deviceName: String = "",
    val enableData: Boolean = true,
    val enableInference: Boolean = true,
    val llamaCppManaged: Boolean = true,
    val llamaCppEndpoint: String = "http://127.0.0.1:11480",
    val llamaCppPort: Int = 11480,
    val llamaCppCtxSize: Int = 4096,
    val llamaCppGpuLayers: String = "0",
    val llamaCppParallel: Int = 1,
    val llamaCppKeepAlive: String = "0",
    val logLevel: String = "info"
)

data class AuditEventRecord(
    val id: Long,
    val timestamp: String,
    val type: String,
    val executionId: String,
    val exitCode: Int,
    val durationMs: Long
)

data class AuditSummaryModel(
    val operatorId: String = "",
    val sessionId: String = "",
    val chainSeq: Long = 0L,
    val chainHash: String = "",
    val recentEvents: List<AuditEventRecord> = emptyList()
)

data class LocalModelRecord(
    val name: String,
    val relPath: String,
    val sizeBytes: Long
)

class OperatorSettingsStore(context: Context) {
    private val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)

    fun load(defaultDeviceName: String): OperatorSettings = OperatorSettings(
        gatewayEndpoint = prefs.getString("gateway_endpoint", "").orEmpty(),
        gatewayHttpsPort = prefs.getInt("gateway_https_port", 8443),
        deviceName = prefs.getString("device_name", null)?.ifBlank { defaultDeviceName } ?: defaultDeviceName,
        enableData = prefs.getBoolean("enable_data", true),
        enableInference = prefs.getBoolean("enable_inference", true),
        llamaCppManaged = prefs.getBoolean("llamacpp_managed", true),
        llamaCppEndpoint = prefs.getString("llamacpp_endpoint", "http://127.0.0.1:11480").orEmpty(),
        llamaCppPort = prefs.getInt("llamacpp_port", 11480),
        llamaCppCtxSize = prefs.getInt("llamacpp_ctx_size", 4096),
        llamaCppGpuLayers = prefs.getString("llamacpp_gpu_layers", "0").orEmpty(),
        llamaCppParallel = prefs.getInt("llamacpp_parallel", 1),
        llamaCppKeepAlive = prefs.getString("llamacpp_keep_alive", "0").orEmpty(),
        logLevel = prefs.getString("log_level", "info").orEmpty()
    )

    fun save(settings: OperatorSettings) {
        prefs.edit()
            .putString("gateway_endpoint", settings.gatewayEndpoint.trim())
            .putInt("gateway_https_port", settings.gatewayHttpsPort)
            .putString("device_name", settings.deviceName.trim())
            .putBoolean("enable_data", settings.enableData)
            .putBoolean("enable_inference", settings.enableInference)
            .putBoolean("llamacpp_managed", settings.llamaCppManaged)
            .putString("llamacpp_endpoint", settings.llamaCppEndpoint.trim())
            .putInt("llamacpp_port", settings.llamaCppPort)
            .putInt("llamacpp_ctx_size", settings.llamaCppCtxSize)
            .putString("llamacpp_gpu_layers", settings.llamaCppGpuLayers.trim())
            .putInt("llamacpp_parallel", settings.llamaCppParallel)
            .putString("llamacpp_keep_alive", settings.llamaCppKeepAlive.trim())
            .putString("log_level", settings.logLevel.trim())
            .apply()
    }

    companion object {
        private const val PREFS_NAME = "ztd_operator_settings"
    }
}

object MobileJsonParsers {
    fun parseAuditSummary(rawJson: String): AuditSummaryModel {
        val root = JSONObject(rawJson)
        val arr = root.optJSONArray("recent_events") ?: JSONArray()
        val events = ArrayList<AuditEventRecord>(arr.length())
        for (i in 0 until arr.length()) {
            val item = arr.getJSONObject(i)
            events.add(
                AuditEventRecord(
                    id = item.optLong("id", 0L),
                    timestamp = item.optString("timestamp", ""),
                    type = item.optString("type", ""),
                    executionId = item.optString("execution_id", ""),
                    exitCode = item.optInt("exit_code", 0),
                    durationMs = item.optLong("duration_ms", 0L)
                )
            )
        }
        return AuditSummaryModel(
            operatorId = root.optString("operator_id", ""),
            sessionId = root.optString("session_id", ""),
            chainSeq = root.optLong("chain_seq", 0L),
            chainHash = root.optString("chain_hash", ""),
            recentEvents = events
        )
    }

    fun parseLocalModels(rawJson: String): List<LocalModelRecord> {
        val arr = JSONArray(rawJson)
        val out = ArrayList<LocalModelRecord>(arr.length())
        for (i in 0 until arr.length()) {
            val item = arr.getJSONObject(i)
            out.add(
                LocalModelRecord(
                    name = item.optString("name", ""),
                    relPath = item.optString("rel_path", ""),
                    sizeBytes = item.optLong("size_bytes", 0L)
                )
            )
        }
        return out
    }
}
