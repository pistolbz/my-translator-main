"""Real-time English / Vietnamese speech translator for Windows, powered by Soniox."""
import asyncio
import os
import queue
import sys
import threading
import tkinter as tk
from pathlib import Path

import customtkinter as ctk

from audio import MIC, SYSTEM, AudioCapture
from soniox import TWO_WAY, SonioxClient
from transcript import Segment, SessionLog

APP_DIR = Path(sys.executable if getattr(sys, "frozen", False) else __file__).parent
CONFIG_DIR = Path(os.environ.get("APPDATA") or Path.home()) / "MyTranslator"
ENV_FILE = CONFIG_DIR / ".env"
LEGACY_ENV_FILE = APP_DIR / ".env"  # older builds kept the key next to the exe
SESSIONS_DIR = APP_DIR / "sessions"
KEY_NAME = "SONIOX_API_KEY"

MAX_BACKLOG_CHUNKS = 300  # about 30s of audio kept while reconnecting
STOP_TIMEOUT_SECONDS = 3

SOURCES = {"Micro": MIC, "Âm thanh máy tính": SYSTEM}
LANGUAGES = {
    "Tiếng Anh": "en",
    "Tiếng Việt": "vi",
    "Tiếng Trung": "zh",
    "Tiếng Nhật": "ja",
    "Tiếng Hàn": "ko",
    "Tiếng Pháp": "fr",
    "Tiếng Đức": "de",
    "Tiếng Tây Ban Nha": "es",
    "Tiếng Thái": "th",
}
AUTO_DETECT = "Tự động"
TWO_WAY_LABEL = "Anh ⇄ Việt (hai chiều)"
SOURCE_LANGUAGES = {AUTO_DETECT: None, **LANGUAGES}
TARGET_LANGUAGES = {TWO_WAY_LABEL: TWO_WAY, "Không dịch": None, **LANGUAGES}
HINT = "Chọn nguồn âm thanh và ngôn ngữ rồi bấm Bắt đầu."

BACKGROUND = "#14161a"
SURFACE = "#1d2026"
TEXT = "#f2f4f7"
MUTED = "#9aa3b2"
FAINT = "#6b7280"
ACCENT = "#7cc4fa"
GREEN = "#2e9e6b"
GREEN_HOVER = "#27875b"
RED = "#d9534f"
RED_HOVER = "#bd4541"
AMBER = "#e5a93c"
GHOST = "#2a2e36"
GHOST_HOVER = "#363b45"


def migrate_legacy_env():
    if ENV_FILE.exists() or not LEGACY_ENV_FILE.exists():
        return
    try:
        CONFIG_DIR.mkdir(parents=True, exist_ok=True)
        ENV_FILE.write_text(LEGACY_ENV_FILE.read_text(encoding="utf-8"), encoding="utf-8")
        LEGACY_ENV_FILE.unlink()
    except OSError:
        pass  # keep using whatever is readable; the next save writes to ENV_FILE


def load_key():
    migrate_legacy_env()
    for env_file in (ENV_FILE, LEGACY_ENV_FILE):
        if not env_file.exists():
            continue
        for line in env_file.read_text(encoding="utf-8").splitlines():
            if line.startswith(f"{KEY_NAME}="):
                return line.split("=", 1)[1].strip()
    return os.environ.get(KEY_NAME, "")


def save_key(key):
    if key != load_key():
        CONFIG_DIR.mkdir(parents=True, exist_ok=True)
        ENV_FILE.write_text(f"{KEY_NAME}={key}\n", encoding="utf-8")


class Session:
    """One capture-to-Soniox run; Soniox I/O lives on its own thread and loop."""

    def __init__(self, api_key, source, source_language, target_language, events):
        self.events = events
        self.stopping = False
        self.loop = asyncio.new_event_loop()
        self.audio = asyncio.Queue()
        self.capture = AudioCapture(source, self._on_chunk)
        client = SonioxClient(
            api_key,
            self.capture.sample_rate,
            self.capture.channels,
            source_language,
            target_language,
            lambda update: events.put(("update", update)),
            lambda status: events.put(("status", status)),
        )
        self.task = self.loop.create_task(client.run(self.audio))
        threading.Thread(target=self._run, daemon=True).start()

    def _on_chunk(self, chunk):
        self.loop.call_soon_threadsafe(self._enqueue, chunk)

    def _enqueue(self, chunk):
        if self.audio.qsize() >= MAX_BACKLOG_CHUNKS:
            self.audio.get_nowait()
        self.audio.put_nowait(chunk)

    def _run(self):
        error = None
        try:
            self.loop.run_until_complete(self.task)
        except asyncio.CancelledError:
            pass
        except Exception as exc:
            # Stopping before any audio arrived makes Soniox answer "No audio received"
            if not self.stopping:
                error = str(exc)
        self.events.put(("done", error))

    def stop(self):
        """Stop capturing, then give Soniox a moment to return the last words."""
        self.stopping = True
        self.capture.stop()
        self.loop.call_soon_threadsafe(self.audio.put_nowait, None)
        self.loop.call_soon_threadsafe(self.loop.call_later, STOP_TIMEOUT_SECONDS, self.task.cancel)

    def close(self):
        self.capture.stop()
        self.loop.close()


class TranscriptView(ctk.CTkFrame):
    """Finished segments stay in place; the current one is redrawn after the `segment` mark."""

    def __init__(self, parent):
        super().__init__(parent, fg_color=SURFACE, corner_radius=12)
        self.text = tk.Text(self, wrap="word", bg=SURFACE, fg=TEXT, bd=0, highlightthickness=0,
                            padx=20, pady=16, state="disabled", cursor="arrow",
                            selectbackground="#3a4a63", font=("Segoe UI", 12))
        self.text.tag_configure("hint", foreground=FAINT, font=("Segoe UI", 12))
        self.text.tag_configure("time", foreground=FAINT, font=("Segoe UI", 9), spacing1=2)
        self.text.tag_configure("original", foreground=MUTED, font=("Segoe UI", 12), spacing1=3)
        self.text.tag_configure("translation", foreground=TEXT, font=("Segoe UI Semibold", 15),
                                spacing1=3, spacing3=14)
        self.text.tag_configure("live", foreground=FAINT, font=("Segoe UI", 12), spacing1=3)
        self.text.tag_configure("live_translation", foreground=ACCENT, font=("Segoe UI Semibold", 15),
                                spacing1=3, spacing3=14)

        scrollbar = ctk.CTkScrollbar(self, command=self.text.yview, button_color=GHOST,
                                     button_hover_color=GHOST_HOVER)
        self.text.configure(yscrollcommand=scrollbar.set)
        scrollbar.pack(side="right", fill="y", padx=(0, 4), pady=8)
        self.text.pack(side="left", fill="both", expand=True, padx=(4, 0), pady=4)
        self.translating = True
        self.clear()

    def render(self, segment):
        if self.showing_hint and not (segment.original or segment.live_original):
            return
        self.showing_hint = False
        follow = self.text.yview()[1] >= 0.999
        self.text.configure(state="normal")
        self.text.delete("segment", "end-1c")
        if segment.started:
            self.text.insert("end", f"{segment.started:%H:%M:%S}\n", "time")
        original = (segment.original + segment.live_original).lstrip()
        if original:
            done = len(segment.original.lstrip())
            # Without a translation below it, the spoken text is the main line
            tags = ("original", "live") if self.translating else ("translation", "live_translation")
            self.text.insert("end", original[:done], tags[0], original[done:] + "\n", tags[1])
        translation = (segment.translation + segment.live_translation).lstrip()
        if translation:
            done = len(segment.translation.lstrip())
            self.text.insert("end", translation[:done], "translation", translation[done:] + "\n", "live_translation")
        self.text.configure(state="disabled")
        if follow:
            self.text.see("end")

    def commit(self):
        self.text.mark_set("segment", "end-1c")

    def clear(self):
        self.text.configure(state="normal")
        self.text.delete("1.0", "end")
        self.text.mark_set("segment", "1.0")
        self.text.mark_gravity("segment", "left")
        self.text.insert("end", HINT, "hint")
        self.text.configure(state="disabled")
        self.showing_hint = True


class App:
    def __init__(self, root):
        self.root = root
        self.session = None
        self.log = None
        self.segment = Segment()
        self.events = queue.Queue()

        root.title("My Translator")
        root.geometry("820x620")
        root.minsize(640, 400)
        root.configure(fg_color=BACKGROUND)

        frame = ctk.CTkFrame(root, fg_color="transparent")
        frame.pack(fill="both", expand=True, padx=16, pady=14)

        header = ctk.CTkFrame(frame, fg_color="transparent")
        header.pack(fill="x")
        ctk.CTkLabel(header, text="My Translator", text_color=TEXT,
                     font=ctk.CTkFont("Segoe UI Semibold", 18)).pack(side="left")
        ctk.CTkButton(header, text="API key", width=70, height=26, fg_color=GHOST, hover_color=GHOST_HOVER,
                      text_color=MUTED, font=ctk.CTkFont("Segoe UI", 12),
                      command=self.toggle_key_row).pack(side="right")
        self.status = tk.StringVar(value="Sẵn sàng")
        ctk.CTkLabel(header, textvariable=self.status, text_color=MUTED,
                     font=ctk.CTkFont("Segoe UI", 12)).pack(side="right", padx=(0, 12))
        self.status_dot = ctk.CTkLabel(header, text="●", text_color=FAINT, font=ctk.CTkFont("Segoe UI", 11))
        self.status_dot.pack(side="right", padx=(0, 6))

        self.key = tk.StringVar(value=load_key())
        self.key_row = ctk.CTkFrame(frame, fg_color="transparent")
        ctk.CTkEntry(self.key_row, textvariable=self.key, show="•", height=32, border_width=0,
                     fg_color=SURFACE, text_color=TEXT, placeholder_text="Soniox API key").pack(fill="x")

        self.controls = ctk.CTkFrame(frame, fg_color="transparent")
        self.controls.pack(fill="x", pady=(12, 8))
        self.source = tk.StringVar(value="Micro")
        self.source_picker = ctk.CTkSegmentedButton(
            self.controls, values=list(SOURCES), variable=self.source, height=36,
            fg_color=GHOST, unselected_color=GHOST, unselected_hover_color=GHOST_HOVER,
            selected_color="#3b6ea5", selected_hover_color="#34618f", text_color=TEXT,
            text_color_disabled=TEXT, font=ctk.CTkFont("Segoe UI", 13))
        self.source_picker.pack(side="left", padx=(0, 10))
        self.start_button = ctk.CTkButton(self.controls, text="Bắt đầu", width=110, height=36, command=self.toggle,
                                          fg_color=GREEN, hover_color=GREEN_HOVER,
                                          font=ctk.CTkFont("Segoe UI Semibold", 13))
        self.start_button.pack(side="left")
        self.topmost = tk.BooleanVar()
        ctk.CTkSwitch(self.controls, text="Luôn trên cùng", variable=self.topmost, text_color=MUTED,
                      progress_color="#3b6ea5", font=ctk.CTkFont("Segoe UI", 12),
                      command=lambda: root.attributes("-topmost", self.topmost.get())).pack(side="right")
        for label, command in (("Xoá", self.clear), ("Mở thư mục lưu", self.open_sessions)):
            ctk.CTkButton(self.controls, text=label, width=70, height=36, fg_color=GHOST, hover_color=GHOST_HOVER,
                          text_color=MUTED, font=ctk.CTkFont("Segoe UI", 12),
                          command=command).pack(side="left", padx=(10, 0))

        languages = ctk.CTkFrame(frame, fg_color="transparent")
        languages.pack(fill="x", pady=(0, 12))
        self.source_language = tk.StringVar(value=AUTO_DETECT)
        self.target_language = tk.StringVar(value=TWO_WAY_LABEL)
        self.source_language_menu = self.language_menu(languages, "Ngôn ngữ nói", SOURCE_LANGUAGES,
                                                       self.source_language)
        self.target_language_menu = self.language_menu(languages, "Dịch sang", TARGET_LANGUAGES,
                                                       self.target_language, self.update_language_menus)
        self.update_language_menus()

        self.view = TranscriptView(frame)
        self.view.pack(fill="both", expand=True)

        if not self.key.get():
            self.toggle_key_row()
        root.protocol("WM_DELETE_WINDOW", self.quit)
        # The windowed exe has no console, so a callback error would otherwise vanish
        root.report_callback_exception = lambda kind, value, tb: self.set_status(f"Lỗi: {value!r}", RED)
        self.poll()

    def language_menu(self, parent, label, options, variable, command=None):
        ctk.CTkLabel(parent, text=label, text_color=MUTED, font=ctk.CTkFont("Segoe UI", 12)).pack(
            side="left", padx=(0, 8))
        menu = ctk.CTkOptionMenu(parent, values=list(options), variable=variable, width=190, height=32,
                                 fg_color=GHOST, button_color=GHOST, button_hover_color=GHOST_HOVER,
                                 text_color=TEXT, text_color_disabled=FAINT, font=ctk.CTkFont("Segoe UI", 13),
                                 dropdown_font=ctk.CTkFont("Segoe UI", 13), dropdown_fg_color=SURFACE,
                                 dropdown_hover_color=GHOST_HOVER, dropdown_text_color=TEXT,
                                 command=lambda choice: command() if command else None)
        menu.pack(side="left", padx=(0, 18))
        return menu

    def update_language_menus(self):
        """Two-way mode detects English and Vietnamese itself, so the spoken language is not a choice."""
        two_way = self.target_language.get() == TWO_WAY_LABEL
        self.source_language_menu.configure(state="disabled" if self.session or two_way else "normal")
        self.target_language_menu.configure(state="disabled" if self.session else "normal")

    def set_status(self, text, color):
        self.status.set(text)
        self.status_dot.configure(text_color=color)

    def toggle_key_row(self):
        if self.key_row.winfo_ismapped():
            self.key_row.pack_forget()
        else:
            self.key_row.pack(fill="x", pady=(10, 0), before=self.controls)

    def toggle(self):
        if self.session:
            self.session.stop()
            self.start_button.configure(state="disabled")
            self.set_status("Đang dừng...", AMBER)
            return

        key = self.key.get().strip()
        if not key:
            self.set_status("Hãy nhập Soniox API key", RED)
            if not self.key_row.winfo_ismapped():
                self.toggle_key_row()
            return
        save_key(key)
        label = self.source.get()
        source_label = self.source_language.get()
        target_label = self.target_language.get()
        target = TARGET_LANGUAGES[target_label]
        try:
            self.session = Session(key, SOURCES[label], SOURCE_LANGUAGES[source_label], target, self.events)
        except (OSError, LookupError) as error:
            self.set_status(f"Không mở được nguồn âm thanh: {error}", RED)
            return
        separator = " → " if target else ", "
        languages = target_label if target == TWO_WAY else f"{source_label}{separator}{target_label.lower()}"
        self.log = SessionLog(SESSIONS_DIR, f"{label} - {languages}")
        self.view.translating = target is not None
        self.set_status("Đang kết nối...", AMBER)
        self.start_button.configure(text="Dừng", fg_color=RED, hover_color=RED_HOVER)
        self.source_picker.configure(state="disabled")
        self.update_language_menus()

    def clear(self):
        self.view.clear()
        self.segment = Segment()

    def open_sessions(self):
        SESSIONS_DIR.mkdir(exist_ok=True)
        os.startfile(SESSIONS_DIR)

    def poll(self):
        while not self.events.empty():
            kind, value = self.events.get()
            if kind == "update":
                self.on_update(value)
            elif kind == "status":
                self.set_status(value, GREEN if value == "Đang nghe..." else AMBER)
            elif kind == "done":
                self.on_done(value)
        self.root.after(30, self.poll)

    def on_update(self, update):
        self.segment.add(update)
        if update.segment_end and self.segment.has_final_text:
            self.finish_segment()
        self.segment.live_original = update.live_original
        self.segment.live_translation = update.live_translation
        self.segment.mark_started()
        self.view.render(self.segment)

    def finish_segment(self):
        self.segment.live_original = self.segment.live_translation = ""
        self.view.render(self.segment)
        self.view.commit()
        try:
            self.log.write(self.segment)
        except OSError as error:
            self.set_status(f"Không lưu được file: {error}", RED)
        self.segment = Segment()

    def flush(self):
        """Keep whatever Soniox finalized for the last, unfinished segment."""
        if self.segment.has_final_text:
            self.finish_segment()
        else:
            self.segment = Segment()
            self.view.render(self.segment)

    def on_done(self, error):
        self.flush()
        self.session.close()
        self.session = None
        self.set_status(error or "Đã dừng", RED if error else FAINT)
        self.start_button.configure(text="Bắt đầu", state="normal", fg_color=GREEN, hover_color=GREEN_HOVER)
        self.source_picker.configure(state="normal")
        self.update_language_menus()

    def quit(self):
        if self.session:
            self.session.capture.stop()
            self.flush()
        self.root.destroy()


def main():
    ctk.set_appearance_mode("dark")
    root = ctk.CTk()
    App(root)
    root.mainloop()


if __name__ == "__main__":
    main()
