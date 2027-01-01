"""WASAPI capture from the default microphone or the default speakers (loopback)."""
import pyaudiowpatch as pyaudio

MIC = "mic"
SYSTEM = "system"


class AudioCapture:
    """Delivers raw PCM s16le at the device's native rate; Soniox accepts it as is."""

    def __init__(self, source, on_chunk):
        self.on_chunk = on_chunk
        self.pa = pyaudio.PyAudio()
        try:
            device = self._find_device(source)
            self.sample_rate = int(device["defaultSampleRate"])
            self.channels = device["maxInputChannels"]
            self.stream = self.pa.open(
                format=pyaudio.paInt16,
                channels=self.channels,
                rate=self.sample_rate,
                input=True,
                input_device_index=device["index"],
                frames_per_buffer=self.sample_rate // 10,
                stream_callback=self._on_audio,
            )
        except Exception:
            self.pa.terminate()
            raise

    def _find_device(self, source):
        if source == SYSTEM:
            return self.pa.get_default_wasapi_loopback()
        index = self.pa.get_host_api_info_by_type(pyaudio.paWASAPI)["defaultInputDevice"]
        if index < 0:
            raise OSError("Không tìm thấy micro.")
        return self.pa.get_device_info_by_index(index)

    def _on_audio(self, data, frame_count, time_info, status):
        self.on_chunk(data)
        return None, pyaudio.paContinue

    def stop(self):
        if self.stream:
            self.stream.stop_stream()
            self.stream.close()
            self.pa.terminate()
            self.stream = None
