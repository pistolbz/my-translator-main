package com.mytranslator.app

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.content.pm.PackageManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.widget.Toast
import okhttp3.Call
import okhttp3.Callback
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject
import java.io.IOException
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.max

const val GITHUB_REPO = "pistolbz/my-translator-main"
const val UPDATE_CHECK_INTERVAL_MILLIS = 6 * 60 * 60 * 1000L // kiểm tra tự động tối đa mỗi 6 giờ

private const val LATEST_RELEASE_URL = "https://api.github.com/repos/$GITHUB_REPO/releases/latest"
private const val BUFFER_SIZE = 16 * 1024
private const val UPDATE_CHANNEL = "updates"
private const val UPDATE_NOTIFICATION_ID = 2

data class ReleaseInfo(
    val version: String,
    val assetName: String,
    val downloadUrl: String,
    val notes: String,
    val sizeBytes: Long,
    val htmlUrl: String,
)

data class DownloadState(
    val release: ReleaseInfo,
    val percent: Int, // -1 khi chưa biết tổng dung lượng
)

interface UpdateUiListener {
    fun onCheckFinished(manual: Boolean, currentVersion: String, result: Result<ReleaseInfo?>)
    fun onDownloadChanged(state: DownloadState?)
}

/** Tách chuỗi phiên bản dạng "v1.2.3", "1.0", "0.1.0-beta" thành danh sách số nguyên. */
fun parseVersion(raw: String): List<Int>? {
    val cleaned = raw.trim()
        .removePrefix("v")
        .removePrefix("V")
        .substringBefore('-')
        .substringBefore('+')
    if (cleaned.isEmpty()) return null
    val parts = cleaned.split('.')
    val numbers = ArrayList<Int>(parts.size)
    for (part in parts) {
        if (part.isEmpty() || !part.all { it in '0'..'9' }) return null
        val number = part.toIntOrNull() ?: return null
        numbers.add(number)
    }
    return numbers
}

fun isNewerVersion(latest: String, current: String): Boolean {
    val latestParts = parseVersion(latest) ?: return false
    val currentParts = parseVersion(current) ?: return false
    val count = max(latestParts.size, currentParts.size)
    for (i in 0 until count) {
        val a = latestParts.getOrElse(i) { 0 }
        val b = currentParts.getOrElse(i) { 0 }
        if (a != b) return a > b
    }
    return false
}

/** Trả về ReleaseInfo nếu JSON release mới hơn [currentVersion] và có file APK tải qua HTTPS. */
fun parseLatestRelease(release: JSONObject, currentVersion: String): ReleaseInfo? {
    if (release.optBoolean("draft") || release.optBoolean("prerelease")) return null
    val tag = release.optString("tag_name").trim()
    if (!isNewerVersion(tag, currentVersion)) return null

    val asset = pickApkAsset(release.optJSONArray("assets") ?: JSONArray()) ?: return null
    val downloadUrl = asset.optString("browser_download_url").trim()
    if (!downloadUrl.startsWith("https://")) return null

    val htmlUrl = release.optString("html_url").trim().takeIf { it.startsWith("https://") }.orEmpty()
    return ReleaseInfo(
        version = tag,
        assetName = asset.optString("name", "update.apk"),
        downloadUrl = downloadUrl,
        notes = release.optString("body").trim(),
        sizeBytes = asset.optLong("size", -1L),
        htmlUrl = htmlUrl,
    )
}

private fun pickApkAsset(assets: JSONArray): JSONObject? {
    var fallback: JSONObject? = null
    for (i in 0 until assets.length()) {
        val asset = assets.optJSONObject(i) ?: continue
        val name = asset.optString("name").lowercase()
        if (!name.endsWith(".apk")) continue
        if (name.contains("release")) return asset
        if (fallback == null) fallback = asset
    }
    return fallback
}

fun currentVersionName(context: Context): String {
    val info = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
        context.packageManager.getPackageInfo(context.packageName, PackageManager.PackageInfoFlags.of(0))
    } else {
        @Suppress("DEPRECATION")
        context.packageManager.getPackageInfo(context.packageName, 0)
    }
    return info.versionName ?: "0"
}

/** Giữ trạng thái kiểm tra và tải cập nhật xuyên suốt vòng đời Activity (xoay màn hình, chuyển app). */
object Updater {
    private val main = Handler(Looper.getMainLooper())
    private val http = OkHttpClient.Builder()
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(60, TimeUnit.SECONDS)
        .build()

    // Chỉ truy cập trên main thread
    var isForeground = false
    var checking = false
        private set
    var pendingPermissionRelease: ReleaseInfo? = null
    var pendingConfirmIntent: Intent? = null
    var activeDownload: DownloadState? = null
        private set
    var listener: UpdateUiListener? = null

    private var currentCall: Call? = null
    private var currentCancelled: AtomicBoolean? = null

    fun takePendingConfirm(context: Context): Intent? {
        val intent = pendingConfirmIntent
        pendingConfirmIntent = null
        if (intent != null) cancelInstallNotification(context)
        return intent
    }

    fun clearPendingConfirm(context: Context) {
        main.post {
            pendingConfirmIntent = null
            cancelInstallNotification(context)
        }
    }

    fun check(context: Context, manual: Boolean): Boolean {
        if (checking || activeDownload != null) return false
        checking = true
        val appContext = context.applicationContext
        val currentVersion = currentVersionName(appContext)
        val request = Request.Builder()
            .url(LATEST_RELEASE_URL)
            .header("Accept", "application/vnd.github+json")
            .header("User-Agent", "MyTranslator-Android")
            .build()
        http.newCall(request).enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                deliverCheck(appContext, manual, currentVersion, Result.failure(e))
            }

            override fun onResponse(call: Call, response: Response) {
                val result = response.use { res ->
                    when {
                        res.code == 404 -> Result.success(null)
                        res.code == 403 || res.code == 429 ->
                            Result.failure(IOException("GitHub tạm giới hạn lượt kiểm tra, thử lại sau."))
                        !res.isSuccessful ->
                            Result.failure(IOException("Không kiểm tra được cập nhật (HTTP ${res.code})."))
                        else -> try {
                            val body = res.body?.string() ?: throw IOException("Phản hồi rỗng từ GitHub.")
                            Result.success(parseLatestRelease(JSONObject(body), currentVersion))
                        } catch (error: JSONException) {
                            Result.failure(IOException("Dữ liệu release từ GitHub không hợp lệ.", error))
                        } catch (error: IOException) {
                            Result.failure(error)
                        }
                    }
                }
                deliverCheck(appContext, manual, currentVersion, result)
            }
        })
        return true
    }

    private fun deliverCheck(
        appContext: Context,
        manual: Boolean,
        currentVersion: String,
        result: Result<ReleaseInfo?>,
    ) {
        main.post {
            checking = false
            if (result.isSuccess) {
                appContext.getSharedPreferences("settings", Context.MODE_PRIVATE)
                    .edit()
                    .putLong("last_update_check", System.currentTimeMillis())
                    .apply()
            }
            listener?.onCheckFinished(manual, currentVersion, result)
        }
    }

    /** Tải APK trực tiếp vào PackageInstaller session và mở hộp thoại cài đặt của hệ thống. */
    fun startDownload(context: Context, release: ReleaseInfo) {
        if (activeDownload != null) return
        val appContext = context.applicationContext
        val cancelled = AtomicBoolean(false)
        val request = Request.Builder()
            .url(release.downloadUrl)
            .header("User-Agent", "MyTranslator-Android")
            .build()
        val call = http.newCall(request)
        currentCall = call
        currentCancelled = cancelled
        activeDownload = DownloadState(release, if (release.sizeBytes > 0) 0 else -1)
        listener?.onDownloadChanged(activeDownload)

        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                if (!cancelled.get()) {
                    finishDownload(call, appContext, "Không tải được bản cập nhật: ${e.message}")
                }
            }

            override fun onResponse(call: Call, response: Response) {
                var sessionId = -1
                var session: PackageInstaller.Session? = null
                try {
                    response.use { res ->
                        if (!res.isSuccessful) {
                            throw IOException("Lỗi tải file (HTTP ${res.code}).")
                        }
                        val body = res.body ?: throw IOException("File cập nhật rỗng.")
                        val total = body.contentLength().takeIf { it > 0 } ?: release.sizeBytes

                        val installer = appContext.packageManager.packageInstaller
                        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
                        if (total > 0) params.setSize(total)
                        sessionId = installer.createSession(params)
                        session = installer.openSession(sessionId)

                        val buffer = ByteArray(BUFFER_SIZE)
                        var downloaded = 0L
                        var lastPercent = -1
                        session!!.openWrite("update.apk", 0, if (total > 0) total else -1L).use { out ->
                            body.byteStream().use { input ->
                                while (!cancelled.get()) {
                                    val read = input.read(buffer)
                                    if (read == -1) break
                                    out.write(buffer, 0, read)
                                    downloaded += read
                                    if (total > 0) {
                                        val percent = ((downloaded * 100) / total).toInt().coerceIn(0, 100)
                                        if (percent != lastPercent) {
                                            lastPercent = percent
                                            updateProgress(call, release, percent)
                                        }
                                    }
                                }
                            }
                            if (!cancelled.get()) {
                                out.flush()
                                session!!.fsync(out)
                            }
                        }

                        if (cancelled.get()) {
                            session?.abandon()
                            session = null
                            sessionId = -1
                            return
                        }

                        val flags = PendingIntent.FLAG_UPDATE_CURRENT or
                            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0
                        val callbackIntent = Intent(appContext, UpdateReceiver::class.java)
                        val pendingIntent = PendingIntent.getBroadcast(appContext, sessionId, callbackIntent, flags)
                        session!!.commit(pendingIntent.intentSender)
                        session!!.close()
                        session = null
                        sessionId = -1
                        finishDownload(call, appContext, null)
                    }
                } catch (error: Exception) {
                    try {
                        val activeSession = session
                        if (activeSession != null) {
                            activeSession.abandon()
                        } else if (sessionId != -1) {
                            appContext.packageManager.packageInstaller.abandonSession(sessionId)
                        }
                    } catch (_: Exception) {
                    }
                    if (!cancelled.get()) {
                        finishDownload(
                            call,
                            appContext,
                            "Cập nhật thất bại: ${error.message ?: error.javaClass.simpleName}",
                        )
                    }
                }
            }
        })
    }

    fun cancelDownload() {
        currentCancelled?.set(true)
        currentCall?.cancel()
        currentCancelled = null
        currentCall = null
        if (activeDownload != null) {
            activeDownload = null
            listener?.onDownloadChanged(null)
        }
    }

    private fun updateProgress(call: Call, release: ReleaseInfo, percent: Int) {
        main.post {
            if (currentCall !== call) return@post
            activeDownload = DownloadState(release, percent)
            listener?.onDownloadChanged(activeDownload)
        }
    }

    private fun finishDownload(call: Call, appContext: Context, error: String?) {
        main.post {
            if (currentCall === call) {
                currentCall = null
                currentCancelled = null
                activeDownload = null
                listener?.onDownloadChanged(null)
            }
            if (error != null) {
                Toast.makeText(appContext, error, Toast.LENGTH_LONG).show()
            }
        }
    }

    /** Mở hộp thoại cài đặt ngay nếu app đang mở, ngược lại hiện thông báo để tránh bị Android 14+ chặn BAL. */
    fun handleUserAction(context: Context, sessionId: Int, confirm: Intent) {
        val appContext = context.applicationContext
        val launchIntent = Intent(confirm).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        main.post {
            if (isForeground) {
                try {
                    appContext.startActivity(launchIntent)
                    return@post
                } catch (_: Exception) {
                    // rơi xuống fallback thông báo nếu hệ thống từ chối mở Activity
                }
            }
            pendingConfirmIntent = launchIntent
            postInstallNotification(appContext, sessionId, launchIntent)
        }
    }

    private fun postInstallNotification(context: Context, sessionId: Int, confirm: Intent) {
        val manager = context.getSystemService(NotificationManager::class.java) ?: return
        val channel = NotificationChannel(UPDATE_CHANNEL, "Cập nhật", NotificationManager.IMPORTANCE_HIGH)
        manager.createNotificationChannel(channel)
        val pending = PendingIntent.getActivity(
            context,
            sessionId,
            confirm,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val notification = Notification.Builder(context, UPDATE_CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("Bản cập nhật đã sẵn sàng")
            .setContentText("Chạm để cài đặt phiên bản mới của My Translator")
            .setContentIntent(pending)
            .setAutoCancel(true)
            .build()
        manager.notify(UPDATE_NOTIFICATION_ID, notification)
    }

    private fun cancelInstallNotification(context: Context) {
        context.applicationContext.getSystemService(NotificationManager::class.java)
            ?.cancel(UPDATE_NOTIFICATION_ID)
    }
}

class UpdateReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
        when (status) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                val confirm = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java)
                } else {
                    @Suppress("DEPRECATION")
                    intent.getParcelableExtra(Intent.EXTRA_INTENT)
                }
                val sessionId = intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, 0)
                if (confirm != null) {
                    Updater.handleUserAction(context, sessionId, confirm)
                }
            }
            PackageInstaller.STATUS_SUCCESS -> {
                Updater.clearPendingConfirm(context)
                showMessage(context, "Đã cập nhật xong.")
            }
            PackageInstaller.STATUS_FAILURE_ABORTED -> {
                Updater.clearPendingConfirm(context)
                showMessage(context, "Đã huỷ cập nhật.")
            }
            PackageInstaller.STATUS_FAILURE_CONFLICT -> {
                Updater.clearPendingConfirm(context)
                showMessage(context, "Không cài đè được: chữ ký APK khác bản đang cài.")
            }
            PackageInstaller.STATUS_FAILURE_STORAGE -> {
                Updater.clearPendingConfirm(context)
                showMessage(context, "Không đủ dung lượng để cài bản cập nhật.")
            }
            else -> {
                Updater.clearPendingConfirm(context)
                val detail = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)
                val message = if (detail.isNullOrBlank()) "Cài đặt thất bại." else "Cài đặt thất bại: $detail"
                showMessage(context, message)
            }
        }
    }

    private fun showMessage(context: Context, message: String) {
        Handler(Looper.getMainLooper()).post {
            Toast.makeText(context.applicationContext, message, Toast.LENGTH_LONG).show()
        }
    }
}
