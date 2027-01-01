"""Soniox real-time client: streams raw PCM, reports transcript and translation."""
import asyncio
import json
from dataclasses import dataclass

import websockets

URL = "wss://stt-rt.soniox.com/transcribe-websocket"
MODEL = "stt-rt-v5"
TWO_WAY = "en-vi"  # target_language value for automatic English / Vietnamese translation

KEEPALIVE_SECONDS = 10  # Soniox drops the stream after 20s without audio or keepalive
OPEN_TIMEOUT_SECONDS = 6  # opens take about 1s; handshakes occasionally stall, so retry early
MAX_RETRIES = 3
RETRYABLE_CODES = {408, 413, 429, 500, 503}
ERROR_MESSAGES = {
    401: "API key không hợp lệ.",
    402: "Tài khoản Soniox hết credit hoặc hết ngân sách.",
    403: "API key không có quyền truy cập.",
}


class SonioxError(Exception):
    def __init__(self, code, message):
        super().__init__(ERROR_MESSAGES.get(code) or f"Lỗi Soniox {code}: {message}")
        self.code = code


@dataclass
class Update:
    original: str = ""
    translation: str = ""
    live_original: str = ""
    live_translation: str = ""
    segment_end: bool = False


def parse_tokens(tokens):
    update = Update()
    for token in tokens:
        text = token["text"]
        if text in ("<end>", "<fin>"):
            update.segment_end = True
        elif token.get("translation_status") == "translation":
            if token.get("is_final"):
                update.translation += text
            else:
                update.live_translation += text
        elif token.get("is_final"):
            update.original += text
        else:
            update.live_original += text
    return update


class SonioxClient:
    def __init__(self, api_key, sample_rate, channels, source_language, target_language, on_update, on_status):
        self.api_key = api_key
        self.sample_rate = sample_rate
        self.channels = channels
        self.source_language = source_language
        self.target_language = target_language
        self.on_update = on_update
        self.on_status = on_status
        self.retries = 0

    async def run(self, audio):
        """Stream chunks from the `audio` queue until it yields None, reconnecting on drops."""
        while True:
            try:
                return await self._stream(audio)
            except SonioxError as error:
                if error.code not in RETRYABLE_CODES:
                    raise
                reason = str(error)
            except (OSError, TimeoutError, websockets.WebSocketException) as error:
                reason = str(error) or type(error).__name__

            self.retries += 1
            if self.retries > MAX_RETRIES:
                raise ConnectionError(f"Mất kết nối: {reason}")
            self.on_status(f"Đang kết nối lại ({self.retries}/{MAX_RETRIES})...")
            await asyncio.sleep(self.retries * 2)

    async def _stream(self, audio):
        headers = {"Authorization": f"Bearer {self.api_key}"}
        async with websockets.connect(URL, additional_headers=headers, open_timeout=OPEN_TIMEOUT_SECONDS) as ws:
            await ws.send(json.dumps(self._config()))
            sender = asyncio.create_task(self._send_audio(ws, audio))
            try:
                self.on_status("Đang nghe...")
                async for raw in ws:
                    message = json.loads(raw)
                    if message.get("error_code"):
                        raise SonioxError(message["error_code"], message.get("error_message"))
                    if message.get("tokens"):
                        self.retries = 0
                        self.on_update(parse_tokens(message["tokens"]))
                    if message.get("finished"):
                        return
            finally:
                sender.cancel()
        raise ConnectionError("Soniox đóng kết nối")

    async def _send_audio(self, ws, audio):
        while True:
            try:
                chunk = await asyncio.wait_for(audio.get(), KEEPALIVE_SECONDS)
            except TimeoutError:
                # Loopback capture delivers nothing while no sound is playing
                await ws.send(json.dumps({"type": "keepalive"}))
                continue
            if chunk is None:
                await ws.send("")  # an empty text frame ends the stream
                return
            await ws.send(chunk)

    def _config(self):
        config = {
            "model": MODEL,
            "audio_format": "pcm_s16le",
            "sample_rate": self.sample_rate,
            "num_channels": self.channels,
            "enable_endpoint_detection": True,
            "enable_language_identification": True,
        }
        if self.target_language == TWO_WAY:
            config["language_hints"] = ["en", "vi"]
            config["translation"] = {"type": "two_way", "language_a": "en", "language_b": "vi"}
            return config
        if self.source_language:
            config["language_hints"] = [self.source_language]  # only a hint: other languages still get through
        if self.target_language:
            config["translation"] = {"type": "one_way", "target_language": self.target_language}
        return config
