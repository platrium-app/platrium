package org.platrium.platrium.core.push

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.util.Log
import androidx.core.app.NotificationCompat
import com.google.firebase.FirebaseApp
import com.google.firebase.FirebaseOptions
import com.google.firebase.messaging.FirebaseMessaging
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeoutOrNull
import org.platrium.platrium.BuildConfig
import org.platrium.platrium.MainActivity
import org.platrium.platrium.PlatriumApplication
import org.platrium.platrium.R

/** Receives push notifications while the app isn't open, through Google's service. */
class PushService : FirebaseMessagingService() {
    private val container get() = (application as PlatriumApplication).container

    override fun onNewToken(token: String) = container.pushTokenChanged(token)

    // Google gives this about 20 seconds, on a thread that may wait.
    override fun onMessageReceived(message: RemoteMessage) {
        val deviceId = message.data["device_id"] ?: return
        when (message.data["type"]) {
            "DRIVE_CHANGED" -> runBlocking { withTimeoutOrNull(LOOK_MILLIS) { container.lookForChanges(deviceId) } }
            // The system shows it itself, unless the app is open.
            else -> message.notification?.let(::show)
        }
    }

    private fun show(notification: RemoteMessage.Notification) {
        getSystemService(NotificationManager::class.java).notify(
            NOTIFICATION_ID,
            NotificationCompat.Builder(this, CHANNEL_ID)
                .setSmallIcon(R.drawable.ic_notification)
                .setContentTitle(notification.title)
                .setContentText(notification.body)
                .setAutoCancel(true)
                .setContentIntent(
                    PendingIntent.getActivity(
                        this, 0, Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP),
                        PendingIntent.FLAG_IMMUTABLE,
                    ),
                )
                .build(),
        )
    }

    companion object {
        /** Also in the manifest. */
        private const val CHANNEL_ID = "messages"
        private const val NOTIFICATION_ID = 2
        private const val LOOK_MILLIS = 15_000L

        /**
         * Asks Google for a token. Does nothing in a build without a Firebase project (see
         * the platrium.firebase properties in build.gradle.kts).
         */
        fun start(context: Context, onToken: (String) -> Unit) {
            if (BuildConfig.FIREBASE_APP_ID.isEmpty()) return
            context.getSystemService(NotificationManager::class.java).createNotificationChannel(
                NotificationChannel(CHANNEL_ID, context.getString(R.string.messages), NotificationManager.IMPORTANCE_DEFAULT),
            )
            FirebaseApp.initializeApp(
                context,
                FirebaseOptions.Builder()
                    .setApplicationId(BuildConfig.FIREBASE_APP_ID)
                    .setProjectId(BuildConfig.FIREBASE_PROJECT_ID)
                    .setApiKey(BuildConfig.FIREBASE_API_KEY)
                    .setGcmSenderId(BuildConfig.FIREBASE_SENDER_ID)
                    .build(),
            )
            FirebaseMessaging.getInstance().token.addOnCompleteListener { task ->
                // A phone without Google's services has none.
                if (task.isSuccessful) onToken(task.result) else Log.w("PushService", "Google gave no push token", task.exception)
            }
        }
    }
}
