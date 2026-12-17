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
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeoutOrNull

/**
 * Keeps the outbound mTLS Operator WebSocket and local llama.cpp inference
 * runtime alive in the background with an explicit persistent notification,
 * network-handoff visibility, and thermal-status monitoring.
 */
class OperatorForegroundService : Service() {
    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)

    private var wakeLock: PowerManager.WakeLock? = null
    private var networkCallback: ConnectivityManager.NetworkCallback? = null
    private val activeNetworks = HashSet<Network>()
    private val networkLock = Any()
    private var thermalListener: Any? = null
    @Volatile
    private var inForeground: Boolean = false

    override fun onCreate() {
        super.onCreate()
        ensureNotificationChannel()
        registerNetworkObserver()
        registerThermalObserver()

        serviceScope.launch {
            OperatorRuntimeController.snapshot
                .map { Triple(it.state, it.operatorId, it.networkStatus) }
                .distinctUntilChanged()
                .collectLatest { (state, operatorId, networkStatus) ->
                    if (!inForeground) return@collectLatest
                    val notification = buildNotification(
                        state = state,
                        operatorId = operatorId,
                        networkStatus = networkStatus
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
                    inForeground = false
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
                inForeground = true
                acquireWakeLock()

                val secrets = OperatorRuntimeController.consumeStartSecrets()
                val linkKey = secrets?.deviceLinkKey.orEmpty()
                val trustPem = secrets?.trustBundlePem
                val identityStore = DeviceIdentityStore(this)
                val settings: OperatorSettings = OperatorSettingsStore(this).load(identityStore.defaultDeviceName())

                serviceScope.launch {
                    val result = OperatorRuntimeController.startOperator(
                        context = applicationContext,
                        settings = settings,
                        deviceLinkKey = linkKey,
                        trustBundlePem = trustPem
                    )
                    if (result.isFailure && !OperatorRuntimeController.isActive()) {
                        releaseWakeLock()
                        inForeground = false
                        stopForeground(STOP_FOREGROUND_REMOVE)
                        stopSelf()
                    }
                }
                return START_NOT_STICKY
            }
        }
        // Defensive: if Android delivered a null/unexpected intent after
        // startForegroundService, satisfy foreground contract and stop cleanly.
        if (!inForeground && !OperatorRuntimeController.isActive()) {
            startForeground(
                NOTIFICATION_ID,
                buildNotification(state = "stopped", operatorId = "", networkStatus = "")
            )
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf()
        }
        return START_NOT_STICKY
    }

    override fun onTimeout(startId: Int, fgsType: Int) {
        serviceScope.launch {
            OperatorRuntimeController.stopOperator()
            releaseWakeLock()
            inForeground = false
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf()
        }
    }

    override fun onDestroy() {
        unregisterNetworkObserver()
        unregisterThermalObserver()
        releaseWakeLock()
        inForeground = false
        if (OperatorRuntimeController.isActive()) {
            runBlocking(Dispatchers.IO) {
                withTimeoutOrNull(5_000L) {
                    OperatorRuntimeController.stopOperator()
                }
            }
        }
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
                synchronized(networkLock) { activeNetworks.add(network) }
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
                val remaining = synchronized(networkLock) {
                    activeNetworks.remove(network)
                    activeNetworks.firstOrNull()
                }
                if (remaining == null) {
                    OperatorRuntimeController.updateNetworkStatus("offline")
                    return
                }
                val caps = cm.getNetworkCapabilities(remaining)
                val transport = when {
                    caps == null -> "online"
                    caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "wifi"
                    caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> "cellular"
                    caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "ethernet"
                    else -> "online"
                }
                OperatorRuntimeController.updateNetworkStatus(transport)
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

        fun start(context: Context, deviceLinkKey: String, trustBundlePem: ByteArray?) {
            OperatorRuntimeController.stageStartSecrets(deviceLinkKey, trustBundlePem)
            val intent = Intent(context, OperatorForegroundService::class.java).apply {
                action = ACTION_START
            }
            context.startForegroundService(intent)
        }

        fun stop(context: Context) {
            context.stopService(Intent(context, OperatorForegroundService::class.java))
        }
    }
}
