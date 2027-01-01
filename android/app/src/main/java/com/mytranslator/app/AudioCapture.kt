package com.mytranslator.app

import android.annotation.SuppressLint
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioPlaybackCaptureConfiguration
import android.media.AudioRecord
import android.media.MediaRecorder
import android.media.projection.MediaProjection
import kotlin.concurrent.thread
import kotlin.math.max

private const val CHUNK_BYTES = SAMPLE_RATE / 10 * 2 // 100ms of 16-bit mono

/** Reads 16 kHz mono PCM from the microphone, or from other apps' playback when given a [projection]. */
class AudioCapture(projection: MediaProjection?, private val onChunk: (ByteArray) -> Unit) {
    @Volatile
    private var running = true
    private val record: AudioRecord

    init {
        record = createRecord(projection)
        check(record.state == AudioRecord.STATE_INITIALIZED) { "Không mở được nguồn âm thanh." }
        record.startRecording()
        thread(name = "audio-capture") {
            while (running) {
                val chunk = ByteArray(CHUNK_BYTES)
                val read = record.read(chunk, 0, chunk.size)
                if (read > 0) onChunk(chunk.copyOf(read))
            }
            record.stop()
            record.release()
        }
    }

    @SuppressLint("MissingPermission") // the activity asks for RECORD_AUDIO before starting the service
    private fun createRecord(projection: MediaProjection?): AudioRecord {
        val format = AudioFormat.Builder()
            .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
            .setSampleRate(SAMPLE_RATE)
            .setChannelMask(AudioFormat.CHANNEL_IN_MONO)
            .build()
        val minBuffer = AudioRecord.getMinBufferSize(
            SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT,
        )
        val builder = AudioRecord.Builder()
            .setAudioFormat(format)
            .setBufferSizeInBytes(max(minBuffer, CHUNK_BYTES) * 4)
        if (projection != null) {
            val config = AudioPlaybackCaptureConfiguration.Builder(projection)
                .addMatchingUsage(AudioAttributes.USAGE_MEDIA)
                .addMatchingUsage(AudioAttributes.USAGE_GAME)
                .addMatchingUsage(AudioAttributes.USAGE_UNKNOWN)
                .build()
            builder.setAudioPlaybackCaptureConfig(config)
        } else {
            builder.setAudioSource(MediaRecorder.AudioSource.VOICE_RECOGNITION)
        }
        return builder.build()
    }

    fun stop() {
        running = false
    }
}
