package com.mytranslator.app

import org.json.JSONArray
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Test
import java.io.File
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

class SonioxTest {
    @Test
    fun parseTokensSplitsFinalLiveAndTranslation() {
        val tokens = JSONArray(
            """[
                {"text":"Hello","is_final":true,"translation_status":"original"},
                {"text":"Xin chào","is_final":true,"translation_status":"translation"},
                {"text":" wor","is_final":false,"translation_status":"original"},
                {"text":" thế","is_final":false,"translation_status":"translation"},
                {"text":"<end>","is_final":true,"translation_status":"none"}
            ]""",
        )
        assertEquals(Update("Hello", "Xin chào", " wor", " thế", true), parseTokens(tokens))
    }

    @Test
    fun tokensWithoutTranslationStatusCountAsOriginal() {
        val update = parseTokens(JSONArray("""[{"text":"Hi","is_final":true}]"""))
        assertEquals("Hi", update.original)
        assertFalse(update.segmentEnd)
    }

    @Test
    fun twoWayConfigIgnoresTheSourceLanguage() {
        val config = buildConfig("fr", TWO_WAY)
        assertEquals("two_way", config.getJSONObject("translation").getString("type"))
        assertEquals("""["en","vi"]""", config.getJSONArray("language_hints").toString())
    }

    @Test
    fun oneWayAndNoTranslationConfigs() {
        val oneWay = buildConfig(null, "ja")
        assertEquals("ja", oneWay.getJSONObject("translation").getString("target_language"))
        assertFalse(oneWay.has("language_hints"))

        val none = buildConfig("vi", null)
        assertFalse(none.has("translation"))
        assertEquals("""["vi"]""", none.getJSONArray("language_hints").toString())
    }

    /** Runs the real client against Soniox when SONIOX_API_KEY and TEST_PCM (16 kHz mono s16le) are set. */
    @Test
    fun liveStreamTranscribesAndTranslates() {
        val key = System.getenv("SONIOX_API_KEY").orEmpty()
        val pcm = System.getenv("TEST_PCM").orEmpty()
        assumeTrue(key.isNotEmpty() && pcm.isNotEmpty())

        val original = StringBuilder()
        val translation = StringBuilder()
        val listening = CountDownLatch(1)
        val done = CountDownLatch(1)
        val startedAt = System.currentTimeMillis()
        var result: String? = "not finished"
        val client = SonioxClient(key, null, TWO_WAY, object : SonioxListener {
            override fun onUpdate(update: Update) {
                original.append(update.original)
                translation.append(update.translation)
            }

            override fun onStatus(status: String) {
                println("status after ${System.currentTimeMillis() - startedAt}ms: $status")
                if (status == "Đang nghe...") listening.countDown()
            }

            override fun onDone(error: String?) {
                println("done: $error")
                result = error
                done.countDown()
            }
        })
        client.start()
        assertTrue(listening.await(30, TimeUnit.SECONDS))
        File(pcm).readBytes().asList().chunked(3200).forEach { chunk ->
            client.send(chunk.toByteArray())
            Thread.sleep(100)
        }
        client.stop()
        assertTrue(done.await(20, TimeUnit.SECONDS))
        println("original: $original\ntranslation: $translation")
        assertNull(result)
        assertTrue(original.isNotBlank())
        assertTrue(translation.isNotBlank())
    }
}
