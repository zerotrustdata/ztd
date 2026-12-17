// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ai.ztd.operator.ui

import ai.ztd.operator.runtime.ManagedFileEntry
import ai.ztd.operator.runtime.OperatorRuntimeController
import ai.ztd.operator.runtime.OperatorRuntimeSnapshot
import ai.ztd.operator.runtime.OperatorSettings
import ai.ztd.operator.runtime.OperatorSettingsStore
import ai.ztd.operator.runtime.WorkspaceAndModelManager
import ai.ztd.operator.security.DeviceIdentityStore
import ai.ztd.operator.service.OperatorForegroundService
import android.app.Application
import android.net.Uri
import java.net.URI
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class MainScreenState(
    val settings: OperatorSettings = OperatorSettings(),
    val deviceLinkKey: String = "",
    val trustBundlePem: ByteArray? = null,
    val trustBundleLabel: String = "",
    val bundledLlamaServerAvailable: Boolean = false,
    val workspaceFiles: List<ManagedFileEntry> = emptyList(),
    val modelFiles: List<ManagedFileEntry> = emptyList(),
    val statusBanner: String? = null
)

class OperatorViewModel(application: Application) : AndroidViewModel(application) {
    private val appContext = application.applicationContext
    private val settingsStore = OperatorSettingsStore(appContext)
    private val identityStore = DeviceIdentityStore(appContext)
    private val storageManager = WorkspaceAndModelManager(appContext)

    val runtime: StateFlow<OperatorRuntimeSnapshot> = OperatorRuntimeController.snapshot

    private val _ui = MutableStateFlow(
        MainScreenState(
            settings = settingsStore.load(identityStore.defaultDeviceName()),
            bundledLlamaServerAvailable = storageManager.bundledLlamaServerBin() != null
        )
    )
    val ui: StateFlow<MainScreenState> = _ui.asStateFlow()

    init {
        refreshFiles()
    }

    fun updateSettings(transform: (OperatorSettings) -> OperatorSettings) {
        var latest: OperatorSettings? = null
        _ui.update { cur ->
            val updated = transform(cur.settings)
            latest = updated
            cur.copy(settings = updated)
        }
        val toPersist = latest ?: return
        viewModelScope.launch(Dispatchers.IO) {
            settingsStore.save(toPersist)
        }
    }

    fun updateDeviceLinkKey(value: String) {
        _ui.update { it.copy(deviceLinkKey = value) }
    }

    fun importTrustBundle(uri: Uri) {
        viewModelScope.launch(Dispatchers.IO) {
            runCatching { storageManager.readTrustBundlePem(uri) }
                .onSuccess { bytes ->
                    _ui.update {
                        it.copy(
                            trustBundlePem = bytes,
                            trustBundleLabel = "${bytes.size} bytes loaded",
                            statusBanner = "Pinned Gateway CA trust bundle loaded"
                        )
                    }
                }
                .onFailure { err ->
                    _ui.update { it.copy(statusBanner = "Trust bundle error: ${err.message}") }
                }
        }
    }

    fun clearTrustBundle() {
        _ui.update { it.copy(trustBundlePem = null, trustBundleLabel = "") }
    }

    fun startOperator() {
        val current = _ui.value
        val endpoint = current.settings.gatewayEndpoint.trim()
        val linkKey = current.deviceLinkKey.trim()
        if (endpoint.isEmpty()) {
            _ui.update { it.copy(statusBanner = "Gateway endpoint is required") }
            return
        }
        if (endpoint.contains("://")) {
            _ui.update { it.copy(statusBanner = "Gateway endpoint should be host or host:port without scheme") }
            return
        }
        if (current.settings.gatewayHttpsPort !in 1..65535) {
            _ui.update { it.copy(statusBanner = "Gateway HTTPS port must be between 1 and 65535") }
            return
        }
        if (linkKey.isEmpty()) {
            _ui.update { it.copy(statusBanner = "Device Link Key is required") }
            return
        }
        if (current.settings.enableInference && current.settings.llamaCppManaged &&
            current.settings.llamaCppPort !in 1..65535
        ) {
            _ui.update { it.copy(statusBanner = "Managed llama-server port must be between 1 and 65535") }
            return
        }
        if (current.settings.enableInference && !current.settings.llamaCppManaged) {
            val rawLlama = current.settings.llamaCppEndpoint.trim()
            val parsed = runCatching { URI(rawLlama) }.getOrNull()
            val scheme = parsed?.scheme?.lowercase()
            val host = parsed?.host?.lowercase()
            val isLoopback = host == "127.0.0.1" || host == "localhost" || host == "::1"
            if (parsed == null || (scheme != "http" && scheme != "https") || !isLoopback) {
                _ui.update { it.copy(statusBanner = "External llama.cpp endpoint must be a loopback http/https URL") }
                return
            }
        }
        settingsStore.save(current.settings)
        OperatorForegroundService.start(appContext, linkKey, current.trustBundlePem)
        _ui.update { it.copy(deviceLinkKey = "", statusBanner = null) }
    }

    fun stopOperator() {
        OperatorForegroundService.stop(appContext)
    }

    fun refreshFiles() {
        viewModelScope.launch(Dispatchers.IO) {
            val workspace = runCatching { storageManager.listWorkspaceFiles() }.getOrDefault(emptyList())
            val models = runCatching { storageManager.listModelFiles() }.getOrDefault(emptyList())
            _ui.update {
                it.copy(
                    workspaceFiles = workspace,
                    modelFiles = models,
                    bundledLlamaServerAvailable = storageManager.bundledLlamaServerBin() != null
                )
            }
        }
    }

    fun importWorkspaceFile(uri: Uri) {
        viewModelScope.launch(Dispatchers.IO) {
            runCatching { storageManager.importWorkspaceFile(uri) }
                .onSuccess { entry ->
                    refreshFiles()
                    _ui.update { it.copy(statusBanner = "Imported workspace file: ${entry.name}") }
                }
                .onFailure { err ->
                    _ui.update { it.copy(statusBanner = "Workspace import failed: ${err.message}") }
                }
        }
    }

    fun deleteWorkspaceFile(name: String) {
        viewModelScope.launch(Dispatchers.IO) {
            storageManager.deleteWorkspaceFile(name)
            refreshFiles()
        }
    }

    fun importModelFile(uri: Uri) {
        viewModelScope.launch(Dispatchers.IO) {
            _ui.update { it.copy(statusBanner = "Importing GGUF model...") }
            runCatching { storageManager.importModelFile(uri) }
                .onSuccess { entry ->
                    refreshFiles()
                    _ui.update { it.copy(statusBanner = "Imported model: ${entry.name}") }
                }
                .onFailure { err ->
                    _ui.update { it.copy(statusBanner = "Model import failed: ${err.message}") }
                }
        }
    }

    fun deleteModelFile(name: String) {
        viewModelScope.launch(Dispatchers.IO) {
            storageManager.deleteModelFile(name)
            refreshFiles()
        }
    }

    fun refreshAuditSummary() {
        viewModelScope.launch {
            OperatorRuntimeController.refreshAuditSummary()
                .onFailure { err ->
                    _ui.update { it.copy(statusBanner = "Audit refresh: ${err.message}") }
                }
        }
    }

    fun clearBanner() {
        _ui.update { it.copy(statusBanner = null) }
    }
}
