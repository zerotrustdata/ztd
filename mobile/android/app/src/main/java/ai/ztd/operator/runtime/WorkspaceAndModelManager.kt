// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ai.ztd.operator.runtime

import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns
import java.io.File
import java.io.IOException

data class ManagedFileEntry(
    val name: String,
    val sizeBytes: Long,
    val lastModifiedMs: Long
)

/**
 * Provisions and manages the three strictly separated Android app directories:
 *   - filesDir/runtime/   (.ztd/ LFEA SQLite DB, Git ledger, sealed secrets)
 *   - filesDir/workspace/ (governed workspace strictly confining file tools)
 *   - filesDir/models/    (GGUF weight root, strictly outside .ztd/ per INV-OP-STOR-04)
 */
class WorkspaceAndModelManager(private val context: Context) {
    val runtimeDir: File = File(context.filesDir, "runtime")
    val workspaceDir: File = File(context.filesDir, "workspace")
    val modelsDir: File = File(context.filesDir, "models")

    fun ensureDirectories() {
        listOf(runtimeDir, workspaceDir, modelsDir).forEach { dir ->
            if (!dir.exists() && !dir.mkdirs()) {
                throw IOException("failed to create directory: ${dir.name}")
            }
        }
    }

    /**
     * Returns the absolute path to the bundled libllama_server.so inside
     * applicationInfo.nativeLibraryDir if present and executable.
     */
    fun bundledLlamaServerBin(): String? {
        val nativeDir = context.applicationInfo.nativeLibraryDir ?: return null
        val server = File(nativeDir, LLAMA_SERVER_LIB_NAME)
        return if (server.exists() && server.isFile) server.absolutePath else null
    }

    fun listWorkspaceFiles(): List<ManagedFileEntry> {
        ensureDirectories()
        return workspaceDir.listFiles()
            ?.filter { it.isFile && it.name != ".ztd" }
            ?.sortedBy { it.name.lowercase() }
            ?.map { ManagedFileEntry(it.name, it.length(), it.lastModified()) }
            ?: emptyList()
    }

    fun listModelFiles(): List<ManagedFileEntry> {
        ensureDirectories()
        return modelsDir.listFiles()
            ?.filter { it.isFile && it.name.endsWith(".gguf", ignoreCase = true) }
            ?.sortedBy { it.name.lowercase() }
            ?.map { ManagedFileEntry(it.name, it.length(), it.lastModified()) }
            ?: emptyList()
    }

    fun importWorkspaceFile(uri: Uri): ManagedFileEntry {
        ensureDirectories()
        val safeName = sanitizeFilename(resolveDisplayName(uri) ?: "imported-${System.currentTimeMillis()}.txt")
        val dest = File(workspaceDir, safeName)
        copyUriToFile(uri, dest)
        return ManagedFileEntry(dest.name, dest.length(), dest.lastModified())
    }

    fun importModelFile(uri: Uri): ManagedFileEntry {
        ensureDirectories()
        val rawName = resolveDisplayName(uri) ?: "model-${System.currentTimeMillis()}.gguf"
        val safeName = sanitizeFilename(rawName)
        require(safeName.endsWith(".gguf", ignoreCase = true)) {
            "only .gguf model files are supported for local llama.cpp inference"
        }
        val dest = File(modelsDir, safeName)
        copyUriToFile(uri, dest)
        return ManagedFileEntry(dest.name, dest.length(), dest.lastModified())
    }

    fun readTrustBundlePem(uri: Uri): ByteArray {
        val bytes = context.contentResolver.openInputStream(uri)?.use { it.readBytes() }
            ?: throw IOException("unable to open selected trust bundle")
        require(bytes.size <= MAX_TRUST_BUNDLE_BYTES) {
            "trust bundle exceeds maximum size (${MAX_TRUST_BUNDLE_BYTES / 1024} KiB)"
        }
        return bytes
    }

    fun deleteWorkspaceFile(name: String): Boolean {
        val safe = sanitizeFilename(name)
        val target = File(workspaceDir, safe)
        return target.exists() && target.isFile && target.delete()
    }

    fun deleteModelFile(name: String): Boolean {
        val safe = sanitizeFilename(name)
        val target = File(modelsDir, safe)
        return target.exists() && target.isFile && target.delete()
    }

    private fun copyUriToFile(uri: Uri, destination: File) {
        val tmp = File(destination.parentFile, "${destination.name}.part")
        try {
            context.contentResolver.openInputStream(uri)?.use { input ->
                tmp.outputStream().use { output ->
                    input.copyTo(output, bufferSize = 64 * 1024)
                }
            } ?: throw IOException("unable to open input stream for URI")
            if (!tmp.renameTo(destination)) {
                tmp.copyTo(destination, overwrite = true)
                tmp.delete()
            }
        } catch (e: Exception) {
            tmp.delete()
            throw e
        }
    }

    private fun resolveDisplayName(uri: Uri): String? {
        context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { cursor ->
            if (cursor.moveToFirst()) {
                val idx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                if (idx >= 0) return cursor.getString(idx)
            }
        }
        return uri.lastPathSegment?.substringAfterLast('/')
    }

    companion object {
        const val LLAMA_SERVER_LIB_NAME = "libllama_server.so"
        private const val MAX_TRUST_BUNDLE_BYTES = 256 * 1024

        /**
         * Strips directory separators and traversal markers from user-supplied
         * filenames so SAF imports can never escape the destination directory
         * or overwrite .ztd runtime state.
         */
        fun sanitizeFilename(raw: String): String {
            val base = raw.trim()
                .substringAfterLast('/')
                .substringAfterLast('\\')
                .replace('\u0000', '_')
            require(base.isNotEmpty() && base != "." && base != ".." && !base.contains("..")) {
                "invalid filename"
            }
            require(!base.equals(".ztd", ignoreCase = true)) {
                "filename conflicts with reserved runtime directory"
            }
            return base
        }
    }
}
