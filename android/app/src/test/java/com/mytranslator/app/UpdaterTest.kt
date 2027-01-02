package com.mytranslator.app

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class UpdaterTest {
    @Test
    fun parseVersionHandlesCommonTagFormats() {
        assertEquals(listOf(1, 0), parseVersion("1.0"))
        assertEquals(listOf(1, 2, 3), parseVersion("v1.2.3"))
        assertEquals(listOf(2, 0), parseVersion("V2.0-beta.1"))
        assertEquals(listOf(0, 1, 0), parseVersion(" 0.1.0+build5 "))
        assertNull(parseVersion(""))
        assertNull(parseVersion("release-latest"))
        assertNull(parseVersion("1.-2"))
        assertNull(parseVersion("+1.0"))
        assertNull(parseVersion("1..0"))
        assertNull(parseVersion("1.a"))
        assertNull(parseVersion("1.999999999999"))
    }

    @Test
    fun isNewerVersionComparesNumericallyWithZeroPadding() {
        assertTrue(isNewerVersion("1.0", "0.1.0"))
        assertTrue(isNewerVersion("v1.0.1", "1.0"))
        assertTrue(isNewerVersion("1.10", "1.2"))
        assertFalse(isNewerVersion("1.0.0", "1.0"))
        assertFalse(isNewerVersion("0.9", "1.0"))
        assertFalse(isNewerVersion("invalid", "1.0"))
    }

    @Test
    fun parseLatestReleasePicksReleaseApkAsset() {
        val json = JSONObject(
            """{
                "tag_name": "v1.1.0",
                "html_url": "https://github.com/pistolbz/my-translator-main/releases/tag/v1.1.0",
                "body": "Sửa lỗi kết nối",
                "draft": false,
                "prerelease": false,
                "assets": [
                    {"name": "MyTranslator.exe", "size": 1000, "browser_download_url": "https://github.com/a/MyTranslator.exe"},
                    {"name": "app-debug.apk", "size": 2000, "browser_download_url": "https://github.com/a/app-debug.apk"},
                    {"name": "MyTranslator-release.apk", "size": 3000, "browser_download_url": "https://github.com/a/MyTranslator-release.apk"}
                ]
            }""",
        )
        val release = parseLatestRelease(json, "1.0")
        assertNotNull(release)
        assertEquals("v1.1.0", release!!.version)
        assertEquals("MyTranslator-release.apk", release.assetName)
        assertEquals("https://github.com/a/MyTranslator-release.apk", release.downloadUrl)
        assertEquals(3000L, release.sizeBytes)
        assertEquals("Sửa lỗi kết nối", release.notes)
    }

    @Test
    fun parseLatestReleaseRejectsOlderDraftMissingApkAndInsecureUrl() {
        val older = JSONObject(
            """{"tag_name":"1.0","assets":[{"name":"app.apk","browser_download_url":"https://example.com/app.apk"}]}""",
        )
        assertNull(parseLatestRelease(older, "1.0"))

        val draft = JSONObject(
            """{"tag_name":"2.0","draft":true,"assets":[{"name":"app.apk","browser_download_url":"https://example.com/app.apk"}]}""",
        )
        assertNull(parseLatestRelease(draft, "1.0"))

        val noApk = JSONObject(
            """{"tag_name":"2.0","assets":[{"name":"MyTranslator.exe","browser_download_url":"https://example.com/app.exe"}]}""",
        )
        assertNull(parseLatestRelease(noApk, "1.0"))

        val httpOnly = JSONObject(
            """{"tag_name":"2.0","assets":[{"name":"app.apk","browser_download_url":"http://example.com/app.apk"}]}""",
        )
        assertNull(parseLatestRelease(httpOnly, "1.0"))
    }
}
