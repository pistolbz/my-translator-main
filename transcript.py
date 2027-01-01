"""Transcript segments and the per-session text file they are saved to."""
from dataclasses import dataclass
from datetime import datetime


@dataclass
class Segment:
    original: str = ""
    translation: str = ""
    live_original: str = ""
    live_translation: str = ""
    started: datetime | None = None

    @property
    def has_final_text(self):
        return bool(self.original.strip() or self.translation.strip())

    def add(self, update):
        self.original += update.original
        self.translation += update.translation
        self.mark_started()

    def mark_started(self):
        if not self.started and (self.original or self.live_original):
            self.started = datetime.now()


class SessionLog:
    """Appends each finished segment right away, so a crash loses nothing. The file
    is only created once there is text, so an empty session leaves no file behind."""

    def __init__(self, folder, source_label):
        self.folder = folder
        self.source_label = source_label
        self.started = datetime.now()
        self.path = folder / f"{self.started:%Y-%m-%d_%H-%M-%S}.txt"

    def write(self, segment):
        self.folder.mkdir(exist_ok=True)
        lines = []
        if not self.path.exists():
            lines += [f"My Translator - {self.started:%d/%m/%Y %H:%M} - {self.source_label}", ""]
        time = segment.started or datetime.now()
        lines += [f"[{time:%H:%M:%S}]", segment.original.strip()]
        if segment.translation.strip():
            lines.append(segment.translation.strip())
        lines.append("")
        with self.path.open("a", encoding="utf-8") as file:
            file.write("\n".join(lines) + "\n")
