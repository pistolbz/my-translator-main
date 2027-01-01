package com.mytranslator.app

import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString
import org.json.JSONArray
import org.json.JSONObject
import java.util.ArrayDeque
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

const val TWO_WAY = "en-vi" // target language value for automatic English / Vietnamese translation
const val SAMPLE_RATE = 16000

private const val URL = "wss://stt-rt.soniox.com/transcribe-websocket"
private const val MODEL = "stt-rt-v5"
private const val OPEN_TIMEOUT_SECONDS = 10L // a slow device can spend several seconds on the first TLS handshake
private const val KEEPALIVE_MILLIS = 10_000L // Soniox drops the stream after 20s without data
private const val MAX_RETRIES = 3
private const val MAX_BACKLOG_CHUNKS = 300 // about 30s of audio kept while reconnecting
private const val STOP_TIMEOUT_SECONDS = 3L
private val RETRYABLE_CODES = setOf(408, 413, 429, 500, 503)
private val ERROR_MESSAGES = mapOf(
    401 to "API key không hợp lệ.",
    402 to "Tài khoản Soniox hết credit hoặc hết ngân sách.",
    403 to "API key không có quyền truy cập.",
)

data class Update(
    val original: String = "",
    val translation: String = "",
    val liveOriginal: String = "",
    val liveTranslation: String = "",
    val segmentEnd: Boolean = false,
)

fun parseTokens(tokens: JSONArray): Update {
    val original = StringBuilder()
    val translation = StringBuilder()
    val liveOriginal = StringBuilder()
    val liveTranslation = StringBuilder()
    var segmentEnd = false
    for (i in 0 until tokens.length()) {
        val token = tokens.getJSONObject(i)
        val text = token.getString("text")
        val final = token.optBoolean("is_final")
        when {
            text == "<end>" || text == "<fin>" -> segmentEnd = true
            token.optString("translation_status") == "translation" ->
                (if (final) translation else liveTranslation).append(text)
            final -> original.append(text)
            else -> liveOriginal.append(text)
        }
    }
    return Update(
        original.toString(), translation.toString(),
        liveOriginal.toString(), liveTranslation.toString(), segmentEnd,
    )
}

fun buildConfig(sourceLanguage: String?, targetLanguage: String?): JSONObject {
    val config = JSONObject()
        .put("model", MODEL)
        .put("audio_format", "pcm_s16le")
        .put("sample_rate", SAMPLE_RATE)
        .put("num_channels", 1)
        .put("enable_endpoint_detection", true)
        .put("enable_language_identification", true)
    if (targetLanguage == TWO_WAY) {
        return config
            .put("language_hints", JSONArray(listOf("en", "vi")))
            .put(
                "translation",
                JSONObject().put("type", "two_way").put("language_a", "en").put("language_b", "vi"),
            )
    }
    // Only a hint: speech in other languages still gets through
    if (sourceLanguage != null) config.put("language_hints", JSONArray(listOf(sourceLanguage)))
    if (targetLanguage != null) {
        config.put("translation", JSONObject().put("type", "one_way").put("target_language", targetLanguage))
    }
    return config
}

interface SonioxListener {
    fun onUpdate(update: Update)
    fun onStatus(status: String)

    /** The stream is over; [error] is null after a normal stop. */
    fun onDone(error: String?)
}

/** Streams PCM to Soniox, keeps it alive and reconnects on drops. Callbacks arrive on background threads. */
class SonioxClient(
    private val apiKey: String,
    private val sourceLanguage: String?,
    private val targetLanguage: String?,
    private val listener: SonioxListener,
    private val url: String = URL,
) {
    private val http = OkHttpClient.Builder()
        .callTimeout(OPEN_TIMEOUT_SECONDS, TimeUnit.SECONDS) // covers the handshake only
        .readTimeout(0, TimeUnit.SECONDS)
        .build()
    private val timer = Executors.newSingleThreadScheduledExecutor()
    private val lock = Any()
    private val backlog = ArrayDeque<ByteArray>()
    private var socket: WebSocket? = null
    private var open = false
    private var stopping = false
    private var finished = false
    private var retries = 0
    private var lastSent = 0L

    fun start() {
        timer.scheduleWithFixedDelay(::keepAlive, KEEPALIVE_MILLIS, KEEPALIVE_MILLIS / 2, TimeUnit.MILLISECONDS)
        connect()
    }

    fun send(chunk: ByteArray) {
        synchronized(lock) {
            if (open) {
                socket?.send(chunk.toByteString())
                lastSent = System.currentTimeMillis()
            } else {
                if (backlog.size >= MAX_BACKLOG_CHUNKS) backlog.poll()
                backlog.add(chunk)
            }
        }
    }

    /** Ends the stream, then gives Soniox a moment to return the last words. */
    fun stop() {
        synchronized(lock) {
            if (finished) return
            stopping = true
            if (open) socket?.send("") // an empty text frame ends the stream
            timer.schedule(Runnable { finish(null) }, STOP_TIMEOUT_SECONDS, TimeUnit.SECONDS)
        }
    }

    private fun connect() {
        val request = Request.Builder().url(url).header("Authorization", "Bearer $apiKey").build()
        synchronized(lock) {
            if (!finished) socket = http.newWebSocket(request, Socket())
        }
    }

    private fun keepAlive() {
        synchronized(lock) {
            if (open && System.currentTimeMillis() - lastSent >= KEEPALIVE_MILLIS) {
                socket?.send("""{"type":"keepalive"}""")
                lastSent = System.currentTimeMillis()
            }
        }
    }

    private fun retry(from: WebSocket, reason: String) {
        synchronized(lock) {
            if (from !== socket) return // already replaced, or cancelled by us
            socket = null
            open = false
            if (stopping || finished) return finish(null)
            retries += 1
            if (retries > MAX_RETRIES) return finish("Mất kết nối: $reason")
            listener.onStatus("Đang kết nối lại ($retries/$MAX_RETRIES)...")
            timer.schedule(Runnable { connect() }, retries * 2L, TimeUnit.SECONDS)
        }
    }

    private fun finish(error: String?) {
        synchronized(lock) {
            if (finished) return
            finished = true
            open = false
            socket?.cancel()
        }
        timer.shutdown()
        http.dispatcher.executorService.shutdown()
        listener.onDone(error)
    }

    private inner class Socket : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) {
            synchronized(lock) {
                webSocket.send(buildConfig(sourceLanguage, targetLanguage).toString())
                while (backlog.isNotEmpty()) webSocket.send(backlog.poll()!!.toByteString())
                open = true
                lastSent = System.currentTimeMillis()
                if (stopping) webSocket.send("")
            }
            listener.onStatus("Đang nghe...")
        }

        override fun onMessage(webSocket: WebSocket, text: String) {
            val message = JSONObject(text)
            val code = message.optInt("error_code")
            if (code != 0) {
                val reason = ERROR_MESSAGES[code] ?: "Lỗi Soniox $code: ${message.optString("error_message")}"
                if (code in RETRYABLE_CODES) {
                    retry(webSocket, reason)
                    webSocket.cancel()
                } else {
                    // Stopping before any audio arrived makes Soniox answer "No audio received"
                    finish(if (stopping) null else reason)
                }
                return
            }
            val tokens = message.optJSONArray("tokens")
            if (tokens != null && tokens.length() > 0) {
                synchronized(lock) { retries = 0 }
                listener.onUpdate(parseTokens(tokens))
            }
            if (message.optBoolean("finished")) finish(null)
        }

        override fun onMessage(webSocket: WebSocket, bytes: ByteString) = Unit

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            retry(webSocket, t.message ?: t.javaClass.simpleName)
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            retry(webSocket, "Soniox đóng kết nối")
        }
    }
}
