// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ai.ztd.operator.service

import ai.ztd.operator.MainActivity
import ai.ztd.operator.R
import ai.ztd.operator.runtime.OperatorRuntimeController
import ai.ztd.operator.runtime.OperatorSettings
import ai.ztd.operator.runtime.OperatorSettingsStore
import ai.ztd.operator.security.DeviceIdentityStore
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import androidx.core.app.NotificationCompat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch

/**
 * Keeps the outbound mTLS Operator WebSocket and local llama.cpp inference
 * runtime alive in the background with an explicit persistent notification,
 * network-handoff visibility, and thermal-status monitoring.
 */
class OperatorForegroundService : Service() {
    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)

    private var wakeLock: PowerManager.WakeLock? = null
    private var networkCallback: ConnectivityManager.NetworkCallback? = null
    private var thermalListener: Any? = null

    override fun onCreate() {
        super.onCreate()
        ensureNotificationChannel()
        registerNetworkObserver()
        registerThermalObserver()

        serviceScope.launch {
            OperatorRuntimeController.snapshot.collectLatest { snap ->
                val notification = buildNotification(
                    state = snap.state,
                    operatorId = snap.operatorId,
                    networkStatus = snap.networkStatus
                )
                val nm = getSystemService(NotificationManager::class.java)
                nm.notify(NOTIFICATION_ID, notification)
            }
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                serviceScope.launch {
                    OperatorRuntimeController.stopOperator()
                    releaseWakeLock()
                    stopForeground(STOP_FOREGROUND_REMOVE)
                    stopSelf()
                }
                return START_NOT_STICKY
            }

            ACTION_START -> {
                startForeground(
                    NOTIFICATION_ID,
                    buildNotification(state = "starting", operatorId = "", networkStatus = "")
                )
                acquireWakeLock()

                val linkKey = intent.getStringExtra(EXTRA_DEVICE_LINK_KEY).orEmpty()
                val trustPem = intent.getByteArrayExtra(EXTRA_TRUST_BUNDLE_PEM)
                val identityStore = DeviceIdentityStore(this)
                val settings: OperatorSettings = OperatorSettingsStore(this).load(identityStore.defaultDeviceName())

                serviceScope.launch {
                    val result = OperatorRuntimeController.startOperator(
                        context = applicationContext,
                        settings = settings,
                        deviceLinkKey = linkKey,
                        trustBundlePem = trustPem
                    )
                    if (result.isFailure) {
                        releaseWakeLock()
                        stopForeground(STOP_FOREGROUND_REMOVE)
                        stopSelf()
                    }
                }
                return START_NOT_STICKY
            }
        }
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        unregisterNetworkObserver()
        unregisterThermalObserver()
        releaseWakeLock()
        serviceScope.cancel()
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun acquireWakeLock() {
        if (wakeLock?.isHeld == true) return
        val pm = getSystemService(PowerManager::class.java)
        wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "ztd:operator-runtime").apply {
            setReferenceCounted(false)
            // Bounded 4-hour safety cap; re-acquired on explicit restart.
            acquire(4L * 60L * 60L * 1000L)
        }
    }

    private fun releaseWakeLock() {
        wakeLock?.let {
            if (it.isHeld) it.release()
        }
        wakeLock = null
    }

    private fun registerNetworkObserver() {
        val cm = getSystemService(ConnectivityManager::class.java) ?: return
        val request = NetworkRequest.Builder()
            .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .build()
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                val caps = cm.getNetworkCapabilities(network)
                val transport = when {
                    caps == null -> "online"
                    caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "wifi"
                    caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> "cellular"
                    caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "ethernet"
                    else -> "online"
                }
                OperatorRuntimeController.updateNetworkStatus(transport)
            }

            override fun onLost(network: Network) {
                OperatorRuntimeController.updateNetworkStatus("offline")
            }
        }
        networkCallback = cb
        cm.registerNetworkCallback(request, cb)
    }

    private fun unregisterNetworkObserver() {
        val cm = getSystemService(ConnectivityManager::class.java) ?: return
        networkCallback?.let { cm.unregisterNetworkCallback(it) }
        networkCallback = null
    }

    private fun registerThermalObserver() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return
        val pm = getSystemService(PowerManager::class.java) ?: return
        val listener = PowerManager.OnThermalStatusChangedListener { status ->
            val label = when (status) {
                PowerManager.THERMAL_STATUS_NONE -> "normal"
                PowerManager.THERMAL_STATUS_LIGHT -> "light"
                PowerManager.THERMAL_STATUS_MODERATE -> "moderate"
                PowerManager.THERMAL_STATUS_SEVERE -> "severe"
                PowerManager.THERMAL_STATUS_CRITICAL -> "critical"
                PowerManager.THERMAL_STATUS_EMERGENCY,
                PowerManager.THERMAL_STATUS_SHUTDOWN -> "emergency"
                else -> "unknown"
            }
            OperatorRuntimeController.updateThermalStatus(label)
        }
        thermalListener = listener
        pm.addThermalStatusListener(listener)
    }

    private fun unregisterThermalObserver() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return
        val pm = getSystemService(PowerManager::class.java) ?: return
        (thermalListener as? PowerManager.OnThermalStatusChangedListener)?.let {
            pm.removeThermalStatusListener(it)
        }
        thermalListener = null
    }

    private fun ensureNotificationChannel() {
        val channel = NotificationChannel(
            CHANNEL_ID,
            getString(R.string.notif_channel_name),
            NotificationManager.IMPORTANCE_LOW
        ).apply {
            description = getString(R.string.notif_channel_desc)
            setShowBadge(false)
        }
        getSystemService(NotificationManager::class.java).createNotificationChannel(channel)
    }

    private fun buildNotification(state: String, operatorId: String, networkStatus: String): Notification {
        val openIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java).apply {
                flags = Intent.FLAG_ACTIVITY_SINGLE_TOP
            },
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        val stopIntent = PendingIntent.getService(
            this,
            1,
            Intent(this, OperatorForegroundService::class.java).apply {
                action = ACTION_STOP
            },
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )

        val subtitle = buildString {
            append("State: ")
            append(state)
            if (operatorId.isNotEmpty()) {
                append(" · ")
                append(operatorId.take(12))
            }
            if (networkStatus.isNotEmpty()) {
                append(" · ")
                append(networkStatus)
            }
        }

        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.app_name))
            .setContentText(subtitle)
            .setSmallIcon(android.R.drawable.stat_sys_data_bluetooth)
            .setOngoing(true)
            .setContentIntent(openIntent)
            .addAction(android.R.drawable.ic_media_pause, "Stop", stopIntent)
            .build()
    }

    companion object {
        private const val CHANNEL_ID = "ztd_operator_runtime"
        private const val NOTIFICATION_ID = 7001

        const val ACTION_START = "ai.ztd.operator.action.START"
        const val ACTION_STOP = "ai.ztd.operator.action.STOP"

        private const val EXTRA_DEVICE_LINK_KEY = "extra_device_link_key"
        private const val EXTRA_TRUST_BUNDLE_PEM = "extra_trust_bundle_pem"

        fun start(context: Context, deviceLinkKey: String, trustBundlePem: ByteArray?) {
            val intent = Intent(context, OperatorForegroundService::class.java).apply {
                action = ACTION_START
                putExtra(EXTRA_DEVICE_LINK_KEY, deviceLinkKey)
                if (trustBundlePem != null && trustBundlePem.isNotEmpty()) {
                    putExtra(EXTRA_TRUST_BUNDLE_PEM, trustBundlePem)
                }
            }
            context.startForegroundService(intent)
        }

        fun stop(context: Context) {
            val intent = Intent(context, OperatorForegroundService::class.java).apply {
                action = ACTION_STOP
            }
            context.startService(intent)
        }
    }
}
