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
        _ui.update { cur ->
            val updated = transform(cur.settings)
            settingsStore.save(updated)
            cur.copy(settings = updated)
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
        if (linkKey.isEmpty()) {
            _ui.update { it.copy(statusBanner = "Device Link Key is required") }
            return
        }
        settingsStore.save(current.settings)
        OperatorForegroundService.start(appContext, linkKey, current.trustBundlePem)
        _ui.update { it.copy(statusBanner = null) }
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
