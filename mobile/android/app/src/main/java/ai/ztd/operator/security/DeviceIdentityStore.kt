// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ai.ztd.operator.security

import android.content.Context
import android.os.Build
import java.util.UUID

/**
 * Provides a stable, app-scoped device identifier and human-readable device
 * label so distinct Android devices never collide on system_fingerprint
 * (INV-OP-FPR-01, INV-OP-FPR-02).
 */
class DeviceIdentityStore(context: Context) {
    private val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)

    fun deviceId(): String = synchronized(lock) {
        val existing = prefs.getString(KEY_DEVICE_ID, null)?.trim()
        if (!existing.isNullOrEmpty()) {
            return existing
        }
        val generated = "android-${UUID.randomUUID()}"
        prefs.edit().putString(KEY_DEVICE_ID, generated).commit()
        return generated
    }

    fun defaultDeviceName(): String {
        val manufacturer = Build.MANUFACTURER?.trim().orEmpty()
        val model = Build.MODEL?.trim().orEmpty()
        val combined = when {
            model.isEmpty() -> "android-operator"
            manufacturer.isNotEmpty() && !model.startsWith(manufacturer, ignoreCase = true) ->
                "$manufacturer-$model"
            else -> model
        }
        return combined.replace(Regex("[^A-Za-z0-9._-]"), "-").take(48).ifEmpty { "android-operator" }
    }

    companion object {
        private val lock = Any()
        private const val PREFS_NAME = "ztd_device_identity"
        private const val KEY_DEVICE_ID = "device_id"
    }
}
