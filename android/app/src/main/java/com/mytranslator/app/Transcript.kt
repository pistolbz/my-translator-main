package com.mytranslator.app

import android.content.ContentResolver
import android.content.ContentValues
import android.net.Uri
import android.os.Environment
import android.provider.MediaStore
import java.io.IOException
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.concurrent.Executors

private fun format(pattern: String, date: Date) = SimpleDateFormat(pattern, Locale.ROOT).format(date)

class Segment {
    var original = ""
    var translation = ""
    var liveOriginal = ""
    var liveTranslation = ""
    var started: Date? = null
    val translating = Live.translating

    val hasFinalText get() = original.isNotBlank() || translation.isNotBlank()
    val isEmpty get() = !hasFinalText && liveOriginal.isBlank() && liveTranslation.isBlank()
    val time get() = started?.let { format("HH:mm:ss", it) } ?: ""

    fun add(update: Update) {
        original += update.original
        translation += update.translation
    }

    fun setLive(update: Update) {
        liveOriginal = update.liveOriginal
        liveTranslation = update.liveTranslation
        if (started == null && !isEmpty) started = Date()
    }

    fun clearLive() {
        liveOriginal = ""
        liveTranslation = ""
    }

    /** The text for a saved session, or for sharing one segment. */
    fun toText() = buildString {
        appendLine("[$time]")
        appendLine(original.trim())
        if (translation.isNotBlank()) appendLine(translation.trim())
        appendLine()
    }
}

/**
 * Appends each finished segment to Download/MyTranslator right away, so a crash loses nothing.
 * The file is only created once there is text, so an empty session leaves no file behind.
 */
class SessionLog(private val resolver: ContentResolver, private val label: String) {
    private val startedAt = Date()
    private val writer = Executors.newSingleThreadExecutor()
    private var uri: Uri? = null

    fun write(segment: Segment, onError: (String) -> Unit) {
        val text = segment.toText()
        writer.execute {
            try {
                val target = uri ?: createFile()
                resolver.openOutputStream(target, "wa")!!.use { it.write(text.toByteArray()) }
            } catch (error: IOException) {
                onError("Không lưu được file: ${error.message}")
            }
        }
    }

    fun close() = writer.shutdown()

    private fun createFile(): Uri {
        val values = ContentValues().apply {
            put(MediaStore.Downloads.DISPLAY_NAME, "${format("yyyy-MM-dd_HH-mm-ss", startedAt)}.txt")
            put(MediaStore.Downloads.MIME_TYPE, "text/plain")
            put(MediaStore.Downloads.RELATIVE_PATH, "${Environment.DIRECTORY_DOWNLOADS}/MyTranslator")
        }
        val created = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
            ?: throw IOException("MediaStore từ chối tạo file")
        val header = "My Translator - ${format("dd/MM/yyyy HH:mm", startedAt)} - $label\n\n"
        resolver.openOutputStream(created, "wa")!!.use { it.write(header.toByteArray()) }
        uri = created
        return created
    }
}

/** What the screen shows. Lives past the activity so rotating or leaving the app keeps the text. Main thread only. */
object Live {
    val segments = ArrayList<Segment>()
    var current = Segment()
    var running = false
    var stopping = false
    var translating = true
    var statusText = "Sẵn sàng"
    var log: SessionLog? = null

    /** Called after each change; the activity coalesces these into at most one redraw per frame budget. */
    var onChange: (() -> Unit)? = null

    fun apply(update: Update) {
        current.add(update)
        if (update.segmentEnd && current.hasFinalText) finishSegment()
        current.setLive(update)
        onChange?.invoke()
    }

    fun setStatus(text: String) {
        statusText = text
        onChange?.invoke()
    }

    /** Keep whatever Soniox finalized for the last, unfinished segment. */
    fun flush() {
        if (current.hasFinalText) finishSegment() else current = Segment()
        onChange?.invoke()
    }

    fun clear() {
        segments.clear()
        current = Segment()
        onChange?.invoke()
    }

    private fun finishSegment() {
        current.clearLive()
        if (current.started == null) current.started = Date()
        log?.write(current) { error -> setStatusLater(error) }
        segments.add(current)
        current = Segment()
    }

    private fun setStatusLater(text: String) {
        android.os.Handler(android.os.Looper.getMainLooper()).post { setStatus(text) }
    }
}
