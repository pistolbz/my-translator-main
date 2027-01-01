package com.mytranslator.app

import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager

private const val CHANNEL = "session"
private const val NOTIFICATION_ID = 1
private const val WAKE_LOCK_MILLIS = 8 * 60 * 60 * 1000L

/** Keeps capture and the Soniox stream alive while the app is in the background or the screen is off. */
class TranslatorService : Service(), SonioxListener {
    private val main = Handler(Looper.getMainLooper())
    private var client: SonioxClient? = null
    private var capture: AudioCapture? = null
    private var projection: MediaProjection? = null
    private var wakeLock: PowerManager.WakeLock? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            stopSession()
        } else if (intent != null && client == null) {
            startSession(intent)
        }
        return START_NOT_STICKY
    }

    private fun startSession(intent: Intent) {
        @Suppress("DEPRECATION") // the typed overload needs Android 13
        val projectionData = intent.getParcelableExtra<Intent>(EXTRA_PROJECTION)
        val type = when {
            Build.VERSION.SDK_INT < Build.VERSION_CODES.R -> ServiceInfo.FOREGROUND_SERVICE_TYPE_MANIFEST
            projectionData != null ->
                ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION or ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
            else -> ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
        }
        try {
            startForeground(NOTIFICATION_ID, notification(), type)
            if (projectionData != null) {
                val manager = getSystemService(MediaProjectionManager::class.java)
                val granted = manager.getMediaProjection(Activity.RESULT_OK, projectionData)
                    ?: error("Android không cấp quyền thu âm thanh máy.")
                granted.registerCallback(object : MediaProjection.Callback() {
                    override fun onStop() = stopSession() // revoked from the status bar
                }, main)
                projection = granted
            }
            val client = SonioxClient(
                intent.getStringExtra(EXTRA_KEY)!!,
                intent.getStringExtra(EXTRA_SOURCE_LANGUAGE),
                intent.getStringExtra(EXTRA_TARGET_LANGUAGE),
                this,
            )
            this.client = client
            capture = AudioCapture(projection, client::send)
            client.start()
            wakeLock = getSystemService(PowerManager::class.java)
                .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "mytranslator:session")
                .apply { acquire(WAKE_LOCK_MILLIS) }
        } catch (error: RuntimeException) {
            end("Không mở được nguồn âm thanh: ${error.message}")
        }
    }

    private fun stopSession() {
        capture?.stop()
        capture = null
        val running = client
        if (running == null) {
            end(null)
        } else {
            Live.stopping = true
            Live.setStatus("Đang dừng...")
            running.stop()
        }
    }

    override fun onUpdate(update: Update) {
        main.post { Live.apply(update) }
    }

    override fun onStatus(status: String) {
        main.post { Live.setStatus(status) }
    }

    override fun onDone(error: String?) {
        main.post { end(error) }
    }

    private fun end(error: String?) {
        capture?.stop()
        capture = null
        client = null
        projection?.stop()
        projection = null
        wakeLock?.takeIf { it.isHeld }?.release()
        Live.flush()
        Live.log?.close()
        Live.log = null
        Live.running = false
        Live.stopping = false
        Live.setStatus(error ?: "Đã dừng")
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun notification(): Notification {
        val channel = NotificationChannel(CHANNEL, "Phiên dịch", NotificationManager.IMPORTANCE_LOW)
        getSystemService(NotificationManager::class.java).createNotificationChannel(channel)
        val open = PendingIntent.getActivity(
            this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE,
        )
        val stop = PendingIntent.getService(
            this, 1, Intent(this, TranslatorService::class.java).setAction(ACTION_STOP), PendingIntent.FLAG_IMMUTABLE,
        )
        return Notification.Builder(this, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(getString(R.string.app_name))
            .setContentText("Đang nghe và dịch")
            .setContentIntent(open)
            .setOngoing(true)
            .addAction(Notification.Action.Builder(null, "Dừng", stop).build())
            .build()
    }

    companion object {
        private const val ACTION_STOP = "stop"
        private const val EXTRA_KEY = "key"
        private const val EXTRA_SOURCE_LANGUAGE = "source_language"
        private const val EXTRA_TARGET_LANGUAGE = "target_language"
        private const val EXTRA_PROJECTION = "projection"

        fun start(context: Context, key: String, source: String?, target: String?, projection: Intent?) {
            val intent = Intent(context, TranslatorService::class.java)
                .putExtra(EXTRA_KEY, key)
                .putExtra(EXTRA_SOURCE_LANGUAGE, source)
                .putExtra(EXTRA_TARGET_LANGUAGE, target)
                .putExtra(EXTRA_PROJECTION, projection)
            context.startForegroundService(intent)
        }

        fun stop(context: Context) {
            context.startService(Intent(context, TranslatorService::class.java).setAction(ACTION_STOP))
        }
    }
}
