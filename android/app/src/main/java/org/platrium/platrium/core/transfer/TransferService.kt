package org.platrium.platrium.core.transfer

import android.app.ForegroundServiceStartNotAllowedException
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import androidx.lifecycle.LifecycleService
import androidx.lifecycle.lifecycleScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.platrium.platrium.MainActivity
import org.platrium.platrium.PlatriumApplication
import org.platrium.platrium.R

/**
 * Keeps the process alive, with a progress notification, while transfers run.
 * The work itself is owned by [TransferManager].
 */
class TransferService : LifecycleService() {
    private val manager get() = (application as PlatriumApplication).container.transfers
    private var lastStartId = 0

    override fun onCreate() {
        super.onCreate()
        getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel(CHANNEL_ID, getString(R.string.transfers), NotificationManager.IMPORTANCE_LOW),
        )
        lifecycleScope.launch {
            // Progress arrives many times a second; the system drops notifications sent that often.
            manager.transfers.collect { transfers ->
                val active = transfers.filter { it.state.isActive }
                if (active.isEmpty()) stop() else show(active)
                delay(UPDATE_INTERVAL_MILLIS)
            }
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        super.onStartCommand(intent, flags, startId)
        lastStartId = startId
        // The system wants this answered for every start, even if the transfer is already over.
        val active = manager.transfers.value.filter { it.state.isActive }
        startForeground(NOTIFICATION_ID, notification(active), ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        if (active.isEmpty()) stop()
        return START_NOT_STICKY
    }

    override fun onBind(intent: Intent): IBinder? = super.onBind(intent)

    /** The system limits how long this may run in a day. Transfers go on for as long as the process lives. */
    override fun onTimeout(startId: Int, fgsType: Int) = stopSelf()

    private fun stop() {
        // Does nothing if another transfer asked for the service meanwhile.
        if (stopSelfResult(lastStartId)) stopForeground(STOP_FOREGROUND_REMOVE)
    }

    private fun show(active: List<Transfer>) =
        getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, notification(active))

    private fun notification(active: List<Transfer>): Notification {
        val only = active.singleOrNull()?.names?.singleOrNull()
        val known = active.filter { it.totalBytes > 0 }
        val total = known.sumOf { it.totalBytes }
        val percent = if (total > 0) (known.sumOf { it.bytes } * 100 / total).toInt() else 0
        val uploading = active.isNotEmpty() && active.all { it.kind == TransferKind.UPLOAD }
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(if (uploading) android.R.drawable.stat_sys_upload else android.R.drawable.stat_sys_download)
            .setContentTitle(
                only ?: if (active.isEmpty()) getString(R.string.transfers)
                else resources.getQuantityString(R.plurals.transfers_running, active.size, active.size),
            )
            .setOnlyAlertOnce(true)
            .setOngoing(true)
            .setProgress(100, percent, total == 0L)
            .setContentIntent(
                PendingIntent.getActivity(
                    this, 0, Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP),
                    PendingIntent.FLAG_IMMUTABLE,
                ),
            )
            .build()
    }

    companion object {
        private const val CHANNEL_ID = "transfers"
        private const val NOTIFICATION_ID = 1
        private const val UPDATE_INTERVAL_MILLIS = 500L

        fun start(context: Context) {
            try {
                ContextCompat.startForegroundService(context, Intent(context, TransferService::class.java))
            } catch (e: IllegalStateException) {
                // Not allowed when the app has just left the screen. The transfer runs anyway,
                // for as long as the system keeps the process.
                if (Build.VERSION.SDK_INT < Build.VERSION_CODES.S || e !is ForegroundServiceStartNotAllowedException) throw e
            }
        }
    }
}
