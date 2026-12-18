// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ai.ztd.operator.ui

import ai.ztd.operator.runtime.ManagedFileEntry
import ai.ztd.operator.runtime.OperatorRuntimeSnapshot
import java.util.Locale
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material.icons.filled.Folder
import androidx.compose.material.icons.filled.Hub
import androidx.compose.material.icons.filled.Security
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ZtdOperatorApp(viewModel: OperatorViewModel) {
    val ui by viewModel.ui.collectAsStateWithLifecycle()
    val runtime by viewModel.runtime.collectAsStateWithLifecycle()
    var selectedTab by remember { mutableIntStateOf(0) }
    val snackbarHostState = remember { SnackbarHostState() }

    val trustPicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri != null) viewModel.importTrustBundle(uri)
    }
    val workspacePicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri != null) viewModel.importWorkspaceFile(uri)
    }
    val modelPicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri != null) viewModel.importModelFile(uri)
    }

    LaunchedEffect(ui.statusBanner) {
        val msg = ui.statusBanner
        if (!msg.isNullOrBlank()) {
            snackbarHostState.showSnackbar(msg)
            viewModel.clearBanner()
        }
    }

    MaterialTheme {
        Scaffold(
            topBar = {
                TopAppBar(
                    title = { Text("ZTD Mobile Operator") }
                )
            },
            snackbarHost = { SnackbarHost(snackbarHostState) },
            bottomBar = {
                NavigationBar {
                    NavigationBarItem(
                        selected = selectedTab == 0,
                        onClick = { selectedTab = 0 },
                        icon = { Icon(Icons.Default.Settings, contentDescription = "Connect") },
                        label = { Text("Connect") }
                    )
                    NavigationBarItem(
                        selected = selectedTab == 1,
                        onClick = { selectedTab = 1 },
                        icon = { Icon(Icons.Default.Hub, contentDescription = "Dashboard") },
                        label = { Text("Dashboard") }
                    )
                    NavigationBarItem(
                        selected = selectedTab == 2,
                        onClick = {
                            selectedTab = 2
                            viewModel.refreshFiles()
                        },
                        icon = { Icon(Icons.Default.Folder, contentDescription = "Storage") },
                        label = { Text("Storage") }
                    )
                    NavigationBarItem(
                        selected = selectedTab == 3,
                        onClick = {
                            selectedTab = 3
                            if (runtime.isRunning) viewModel.refreshAuditSummary()
                        },
                        icon = { Icon(Icons.Default.Security, contentDescription = "Audit") },
                        label = { Text("Audit") }
                    )
                }
            }
        ) { padding ->
            when (selectedTab) {
                0 -> ConnectScreen(
                    ui = ui,
                    runtime = runtime,
                    viewModel = viewModel,
                    onPickTrustBundle = { trustPicker.launch(arrayOf("*/*")) },
                    modifier = Modifier.padding(padding)
                )

                1 -> DashboardScreen(
                    runtime = runtime,
                    onStop = viewModel::stopOperator,
                    modifier = Modifier.padding(padding)
                )

                2 -> StorageScreen(
                    ui = ui,
                    onImportModel = { modelPicker.launch(arrayOf("*/*")) },
                    onDeleteModel = viewModel::deleteModelFile,
                    onImportWorkspace = { workspacePicker.launch(arrayOf("*/*")) },
                    onDeleteWorkspace = viewModel::deleteWorkspaceFile,
                    modifier = Modifier.padding(padding)
                )

                3 -> AuditScreen(
                    runtime = runtime,
                    onRefresh = viewModel::refreshAuditSummary,
                    modifier = Modifier.padding(padding)
                )
            }
        }
    }
}

@Composable
private fun ConnectScreen(
    ui: MainScreenState,
    runtime: OperatorRuntimeSnapshot,
    viewModel: OperatorViewModel,
    onPickTrustBundle: () -> Unit,
    modifier: Modifier = Modifier
) {
    val editable = !runtime.isRunning
    Column(
        modifier = modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        Text("Remote Gateway Uplink", style = MaterialTheme.typography.titleMedium)

        OutlinedTextField(
            value = ui.settings.gatewayEndpoint,
            onValueChange = { v -> viewModel.updateSettings { it.copy(gatewayEndpoint = v) } },
            label = { Text("Gateway Host (e.g. 192.168.1.62 or gw.example.com)") },
            singleLine = true,
            enabled = editable,
            modifier = Modifier.fillMaxWidth()
        )

        Row(horizontalArrangement = Arrangement.spacedBy(12.dp), modifier = Modifier.fillMaxWidth()) {
            OutlinedTextField(
                value = ui.settings.gatewayHttpsPort.toString(),
                onValueChange = { v ->
                    v.toIntOrNull()?.let { port ->
                        viewModel.updateSettings { it.copy(gatewayHttpsPort = port) }
                    }
                },
                label = { Text("HTTPS Port") },
                singleLine = true,
                enabled = editable,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                modifier = Modifier.weight(1f)
            )
            OutlinedTextField(
                value = ui.settings.deviceName,
                onValueChange = { v -> viewModel.updateSettings { it.copy(deviceName = v) } },
                label = { Text("Device Label") },
                singleLine = true,
                enabled = editable,
                modifier = Modifier.weight(2f)
            )
        }

        OutlinedTextField(
            value = ui.deviceLinkKey,
            onValueChange = viewModel::updateDeviceLinkKey,
            label = { Text("Device Link Key (ztd operator link-key)") },
            singleLine = true,
            enabled = editable,
            visualTransformation = PasswordVisualTransformation(),
            modifier = Modifier.fillMaxWidth()
        )

        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            OutlinedButton(onClick = onPickTrustBundle, enabled = editable) {
                Text(if (ui.trustBundlePem == null) "Pin Gateway CA PEM (Optional)" else "Replace CA PEM")
            }
            if (ui.trustBundleLabel.isNotEmpty()) {
                Text(ui.trustBundleLabel, style = MaterialTheme.typography.bodySmall)
                OutlinedButton(onClick = viewModel::clearTrustBundle, enabled = editable) {
                    Text("Clear")
                }
            }
        }

        HorizontalDivider()
        Text("Capabilities (WORKSPACE_ONLY Profile)", style = MaterialTheme.typography.titleMedium)

        LabeledSwitch(
            title = "Workspace Data (read_file, file_edit, list_directory)",
            subtitle = "Strictly confined to app workspace; shell execution disabled",
            checked = ui.settings.enableData,
            enabled = editable,
            onCheckedChange = { checked -> viewModel.updateSettings { it.copy(enableData = checked) } }
        )

        LabeledSwitch(
            title = "On-Device Inference (llama.cpp)",
            subtitle = "Serves GGUF models from local models directory",
            checked = ui.settings.enableInference,
            enabled = editable,
            onCheckedChange = { checked -> viewModel.updateSettings { it.copy(enableInference = checked) } }
        )

        if (ui.settings.enableInference) {
            LabeledSwitch(
                title = "Managed libllama_server.so",
                subtitle = if (ui.bundledLlamaServerAvailable) {
                    "Bundled native llama-server detected (key-gated 127.0.0.1)"
                } else {
                    "Bundled binary not found; switch off for external loopback endpoint"
                },
                checked = ui.settings.llamaCppManaged,
                enabled = editable,
                onCheckedChange = { checked -> viewModel.updateSettings { it.copy(llamaCppManaged = checked) } }
            )

            if (ui.settings.llamaCppManaged) {
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp), modifier = Modifier.fillMaxWidth()) {
                    OutlinedTextField(
                        value = ui.settings.llamaCppPort.toString(),
                        onValueChange = { v -> v.toIntOrNull()?.let { p -> viewModel.updateSettings { it.copy(llamaCppPort = p) } } },
                        label = { Text("Loopback Port") },
                        singleLine = true,
                        enabled = editable,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                        modifier = Modifier.weight(1f)
                    )
                    OutlinedTextField(
                        value = ui.settings.llamaCppCtxSize.toString(),
                        onValueChange = { v -> v.toIntOrNull()?.let { c -> viewModel.updateSettings { it.copy(llamaCppCtxSize = c) } } },
                        label = { Text("Context Size") },
                        singleLine = true,
                        enabled = editable,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                        modifier = Modifier.weight(1f)
                    )
                }
                OutlinedTextField(
                    value = ui.settings.llamaCppGpuLayers,
                    onValueChange = { v -> viewModel.updateSettings { it.copy(llamaCppGpuLayers = v) } },
                    label = { Text("GPU Layers (0 for CPU, auto/all for Vulkan)") },
                    singleLine = true,
                    enabled = editable,
                    modifier = Modifier.fillMaxWidth()
                )
            } else {
                OutlinedTextField(
                    value = ui.settings.llamaCppEndpoint,
                    onValueChange = { v -> viewModel.updateSettings { it.copy(llamaCppEndpoint = v) } },
                    label = { Text("External Loopback Endpoint") },
                    singleLine = true,
                    enabled = editable,
                    modifier = Modifier.fillMaxWidth()
                )
            }
        }

        if (!runtime.lastError.isNullOrBlank()) {
            Text(
                text = "Last error: ${runtime.lastError}",
                color = MaterialTheme.colorScheme.error,
                style = MaterialTheme.typography.bodySmall
            )
        }

        Spacer(Modifier.height(4.dp))
        if (runtime.isRunning) {
            Button(
                onClick = viewModel::stopOperator,
                colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.error),
                modifier = Modifier.fillMaxWidth()
            ) {
                Text("Stop Operator (${runtime.state})")
            }
        } else {
            Button(
                onClick = viewModel::startOperator,
                modifier = Modifier.fillMaxWidth()
            ) {
                Text("Enroll & Start Operator")
            }
        }
    }
}

@Composable
private fun DashboardScreen(
    runtime: OperatorRuntimeSnapshot,
    onStop: () -> Unit,
    modifier: Modifier = Modifier
) {
    Column(
        modifier = modifier
            .fillMaxSize()
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        Card(modifier = Modifier.fillMaxWidth()) {
            Column(modifier = Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text("State: ${runtime.state.uppercase()}", style = MaterialTheme.typography.titleMedium)
                if (runtime.detail.isNotEmpty()) {
                    Text("Detail: ${runtime.detail}", style = MaterialTheme.typography.bodySmall)
                }
                Text("Operator ID: ${runtime.operatorId.ifEmpty { "—" }}", fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
                Text("Session ID: ${runtime.sessionId.ifEmpty { "—" }}", fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
                Text(
                    "Actuator ML-DSA-65: ${runtime.actuatorKeyHex.take(24).ifEmpty { "—" }}",
                    fontFamily = FontFamily.Monospace,
                    style = MaterialTheme.typography.bodySmall
                )
                Text("Network: ${runtime.networkStatus} · Thermal: ${runtime.thermalStatus}", style = MaterialTheme.typography.bodySmall)
                if (runtime.isRunning) {
                    Spacer(Modifier.height(4.dp))
                    OutlinedButton(onClick = onStop) { Text("Stop Operator") }
                }
            }
        }

        Text("Operational Logs (Metadata Only)", style = MaterialTheme.typography.titleSmall)
        LazyColumn(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(4.dp)
        ) {
            items(runtime.logs.asReversed(), key = { it.id }) { line ->
                Text(
                    text = "[${line.level}] ${line.component}: ${line.message}",
                    fontFamily = FontFamily.Monospace,
                    style = MaterialTheme.typography.bodySmall
                )
            }
        }
    }
}

@Composable
private fun StorageScreen(
    ui: MainScreenState,
    onImportModel: () -> Unit,
    onDeleteModel: (String) -> Unit,
    onImportWorkspace: () -> Unit,
    onDeleteWorkspace: (String) -> Unit,
    modifier: Modifier = Modifier
) {
    LazyColumn(
        modifier = modifier
            .fillMaxSize()
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        item {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text("GGUF Models (${ui.modelFiles.size})", style = MaterialTheme.typography.titleMedium)
                OutlinedButton(onClick = onImportModel) { Text("Import .gguf") }
            }
        }
        if (ui.modelFiles.isEmpty()) {
            item { Text("No GGUF models imported yet.", style = MaterialTheme.typography.bodySmall) }
        } else {
            items(ui.modelFiles, key = { "model:${it.name}" }) { entry ->
                ManagedFileRow(entry = entry, onDelete = { onDeleteModel(entry.name) })
            }
        }

        item { HorizontalDivider() }

        item {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text("Governed Workspace (${ui.workspaceFiles.size})", style = MaterialTheme.typography.titleMedium)
                OutlinedButton(onClick = onImportWorkspace) { Text("Import File") }
            }
        }
        if (ui.workspaceFiles.isEmpty()) {
            item { Text("Workspace is empty. Import files to expose them to governed file tools.", style = MaterialTheme.typography.bodySmall) }
        } else {
            items(ui.workspaceFiles, key = { "ws:${it.name}" }) { entry ->
                ManagedFileRow(entry = entry, onDelete = { onDeleteWorkspace(entry.name) })
            }
        }
    }
}

@Composable
private fun ManagedFileRow(entry: ManagedFileEntry, onDelete: () -> Unit) {
    Card(modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 12.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(entry.name, style = MaterialTheme.typography.bodyMedium)
                Text(formatBytes(entry.sizeBytes), style = MaterialTheme.typography.bodySmall)
            }
            IconButton(onClick = onDelete) {
                Icon(Icons.Default.Delete, contentDescription = "Delete ${entry.name}")
            }
        }
    }
}

@Composable
private fun AuditScreen(
    runtime: OperatorRuntimeSnapshot,
    onRefresh: () -> Unit,
    modifier: Modifier = Modifier
) {
    Column(
        modifier = modifier
            .fillMaxSize()
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text("Local-First Audit Evidence", style = MaterialTheme.typography.titleMedium)
            OutlinedButton(onClick = onRefresh, enabled = runtime.isRunning) { Text("Refresh") }
        }

        val summary = runtime.auditSummary
        if (summary == null) {
            Text(
                if (runtime.isRunning) "Tap Refresh to query the local LFEA SQLite ledger."
                else "Start the Operator to inspect local signed audit metadata.",
                style = MaterialTheme.typography.bodySmall
            )
        } else {
            Card(modifier = Modifier.fillMaxWidth()) {
                Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text("Chain Seq: ${summary.chainSeq}", style = MaterialTheme.typography.bodyMedium)
                    Text(
                        "Chain Head: ${summary.chainHash.take(32).ifEmpty { "—" }}",
                        fontFamily = FontFamily.Monospace,
                        style = MaterialTheme.typography.bodySmall
                    )
                }
            }
            LazyColumn(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                items(summary.recentEvents, key = { it.id }) { ev ->
                    Card(modifier = Modifier.fillMaxWidth()) {
                        Column(modifier = Modifier.padding(10.dp)) {
                            Text("#${ev.id} · ${ev.type}", style = MaterialTheme.typography.bodyMedium)
                            Text(
                                "${ev.timestamp} · exit=${ev.exitCode} · ${ev.durationMs}ms",
                                style = MaterialTheme.typography.bodySmall
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun LabeledSwitch(
    title: String,
    subtitle: String,
    checked: Boolean,
    enabled: Boolean,
    onCheckedChange: (Boolean) -> Unit
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically
    ) {
        Column(modifier = Modifier.weight(1f).padding(end = 12.dp)) {
            Text(title, style = MaterialTheme.typography.bodyMedium)
            Text(subtitle, style = MaterialTheme.typography.bodySmall)
        }
        Switch(checked = checked, onCheckedChange = onCheckedChange, enabled = enabled)
    }
}

private fun formatBytes(bytes: Long): String = when {
    bytes >= 1024L * 1024L * 1024L -> String.format(Locale.US, "%.2f GiB", bytes.toDouble() / (1024.0 * 1024.0 * 1024.0))
    bytes >= 1024L * 1024L -> String.format(Locale.US, "%.1f MiB", bytes.toDouble() / (1024.0 * 1024.0))
    bytes >= 1024L -> String.format(Locale.US, "%.1f KiB", bytes.toDouble() / 1024.0)
    else -> "$bytes B"
}
