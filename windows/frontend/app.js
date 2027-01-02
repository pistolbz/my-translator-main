(() => {
    const $ = (id) => document.getElementById(id);

    const statusDot = $("statusDot");
    const statusText = $("statusText");
    const updateBtn = $("updateBtn");
    const keyBtn = $("keyBtn");
    const keyRow = $("keyRow");
    const keyInput = $("keyInput");
    const geminiKeyInput = $("geminiKeyInput");
    const enginePicker = $("enginePicker");
    const translatorPicker = $("translatorPicker");
    const sourcePicker = $("sourcePicker");
    const startBtn = $("startBtn");
    const clearBtn = $("clearBtn");
    const sessionsBtn = $("sessionsBtn");
    const errorLogBtn = $("errorLogBtn");
    const topmostSwitch = $("topmostSwitch");
    const sourceLang = $("sourceLang");
    const targetLang = $("targetLang");
    const transcript = $("transcript");
    const hint = $("hint");
    const jumpBtn = $("jumpBtn");

    const updateModal = $("updateModal");
    const modalVersions = $("modalVersions");
    const modalNotes = $("modalNotes");
    const modalCloseBtn = $("modalCloseBtn");
    const modalGithubBtn = $("modalGithubBtn");
    const modalDownloadBtn = $("modalDownloadBtn");

    let appVersion = "0.1.0";
    let twoWayValue = "en-vi";
    let selectedEngine = "soniox";
    let selectedTranslator = "soniox";
    let savedSonioxTranslator = "soniox";
    let selectedSource = "mic";
    let running = false;
    let stopping = false;
    let following = true;
    let preferRelaxedSimd = true;
    let tinyStarting = false;
    let tinyCancelled = false;
    const segmentNodes = new Map();

    // TinyASR Web Worker (khởi tạo lười khi người dùng chọn chạy Offline)
    let tinyWorker = null;
    let workerReqId = 0;
    const pendingWorkerReqs = new Map();

    const api = () => window.go.main.App;

    function ensureTinyWorker() {
        if (tinyWorker) return tinyWorker;
        tinyWorker = new Worker("./tinyasr-worker.js");
        tinyWorker.onmessage = async (ev) => {
            const msg = ev.data;
            if (msg.type === "started") {
                const req = pendingWorkerReqs.get(msg.reqId);
                if (req) {
                    pendingWorkerReqs.delete(msg.reqId);
                    req.resolve();
                }
            } else if (msg.type === "events") {
                if (msg.events) {
                    api().OnTinyASREvents(msg.events).catch(() => {});
                }
            } else if (msg.type === "finished") {
                try {
                    if (msg.events && msg.events !== "[]") {
                        await api().OnTinyASREvents(msg.events);
                    }
                } finally {
                    api().FinishTinyASR("").catch(() => {});
                }
            } else if (msg.type === "error") {
                const req = msg.reqId ? pendingWorkerReqs.get(msg.reqId) : null;
                if (req) {
                    pendingWorkerReqs.delete(msg.reqId);
                    const err = new Error(msg.message || "Lỗi TinyASR");
                    err.code = msg.code || "";
                    req.reject(err);
                } else {
                    api().FinishTinyASR(`Lỗi TinyASR: ${msg.message || "không xác định"}`).catch(() => {});
                }
            }
        };
        tinyWorker.onerror = (err) => {
            const message = err && err.message ? err.message : "Worker TinyASR gặp sự cố";
            for (const req of pendingWorkerReqs.values()) {
                req.reject(new Error(message));
            }
            pendingWorkerReqs.clear();
            api().FinishTinyASR(`Lỗi TinyASR: ${message}`).catch(() => {});
        };
        return tinyWorker;
    }

    function startTinyWorkerSession(info) {
        const w = ensureTinyWorker();
        const reqId = ++workerReqId;
        return new Promise((resolve, reject) => {
            pendingWorkerReqs.set(reqId, { resolve, reject });
            w.postMessage({
                type: "start",
                reqId,
                wasmFile: info.wasmFile,
                vadFile: info.vadFile,
                modelFile: info.modelFile,
                langCode: info.langCode,
            });
        });
    }

    function setStatus(text, color = "faint") {
        statusText.textContent = text;
        statusDot.className = `dot ${color}`;
    }

    function syncActiveButtons(container, activeValue) {
        for (const btn of container.querySelectorAll("button")) {
            btn.classList.toggle("active", btn.dataset.value === activeValue);
        }
    }

    function updateControlStates() {
        const isTiny = selectedEngine === "tinyasr";
        const isTranslating = targetLang.value !== "";
        const sonioxNativeTwoWay = !isTiny && selectedTranslator === "soniox" && targetLang.value === twoWayValue;

        // TinyASR cần 1 ngôn ngữ cụ thể (không dùng "Tự động")
        const autoOpt = sourceLang.querySelector('option[value=""]');
        if (autoOpt) {
            autoOpt.disabled = isTiny;
        }
        if (isTiny && sourceLang.value === "") {
            sourceLang.value = "vi";
        }

        // Khi dùng TinyASR, bộ dịch duy nhất là Gemini
        if (isTiny && selectedTranslator !== "gemini") {
            selectedTranslator = "gemini";
            syncActiveButtons(translatorPicker, selectedTranslator);
        }

        sourceLang.disabled = running || sonioxNativeTwoWay;
        targetLang.disabled = running;

        for (const btn of enginePicker.querySelectorAll("button")) {
            btn.disabled = running;
        }
        for (const btn of sourcePicker.querySelectorAll("button")) {
            btn.disabled = running;
        }
        for (const btn of translatorPicker.querySelectorAll("button")) {
            const sonioxOnlyDisabled = isTiny && btn.dataset.value === "soniox";
            btn.disabled = running || !isTranslating || sonioxOnlyDisabled;
        }

        startBtn.disabled = stopping;
        if (running) {
            startBtn.textContent = "Dừng";
            startBtn.classList.remove("start");
            startBtn.classList.add("stop");
        } else {
            startBtn.textContent = "Bắt đầu";
            startBtn.classList.remove("stop");
            startBtn.classList.add("start");
        }
    }

    function populateSelect(select, options, defaultValue) {
        select.innerHTML = "";
        for (const opt of options) {
            const el = document.createElement("option");
            el.value = opt.value;
            el.textContent = opt.label;
            select.appendChild(el);
        }
        select.value = defaultValue;
    }

    function populateSegmented(container, options, currentValue, onSelect) {
        container.innerHTML = "";
        for (const item of options) {
            const btn = document.createElement("button");
            btn.type = "button";
            btn.dataset.value = item.value;
            btn.textContent = item.label;
            if (item.value === currentValue) btn.classList.add("active");
            btn.addEventListener("click", () => {
                if (btn.disabled || running) return;
                onSelect(item.value);
                syncActiveButtons(container, item.value);
            });
            container.appendChild(btn);
        }
    }

    function onEngineChange(nextEngine) {
        if (nextEngine === selectedEngine) return;
        if (selectedEngine === "soniox") {
            savedSonioxTranslator = selectedTranslator;
        }
        selectedEngine = nextEngine;
        if (selectedEngine === "tinyasr") {
            selectedTranslator = "gemini";
            syncActiveButtons(translatorPicker, selectedTranslator);
            if (sourceLang.value === "") sourceLang.value = "vi";
            setStatus("TinyASR Offline: chép lời miễn phí, có thể dịch bằng Gemini API", "faint");
        } else {
            selectedTranslator = savedSonioxTranslator;
            syncActiveButtons(translatorPicker, selectedTranslator);
            setStatus("Sẵn sàng", "faint");
        }
        updateControlStates();
    }

    function onTranslatorChange(nextTranslator) {
        if (nextTranslator === selectedTranslator) return;
        selectedTranslator = nextTranslator;
        if (selectedEngine === "soniox") {
            savedSonioxTranslator = nextTranslator;
        }
        updateControlStates();
    }

    function isNearBottom() {
        return transcript.scrollHeight - transcript.scrollTop - transcript.clientHeight <= 24;
    }

    function scrollToEnd() {
        transcript.scrollTop = transcript.scrollHeight;
    }

    function buildLine(finalText, liveText) {
        const combined = (finalText + liveText).trimStart();
        const doneLen = Math.min(finalText.trimStart().length, combined.length);
        return {
            done: combined.slice(0, doneLen),
            live: combined.slice(doneLen),
            empty: combined.length === 0,
        };
    }

    function setLineContent(el, line) {
        el.textContent = "";
        if (line.done) el.appendChild(document.createTextNode(line.done));
        if (line.live) {
            const span = document.createElement("span");
            span.className = "live";
            span.textContent = line.live;
            el.appendChild(span);
        }
    }

    function renderSegment(seg) {
        const origLine = buildLine(seg.original || "", seg.liveOriginal || "");
        const transLine = buildLine(seg.translation || "", seg.liveTranslation || "");
        if (origLine.empty && transLine.empty) return;

        hint.classList.add("hidden");

        let node = segmentNodes.get(seg.id);
        if (!node) {
            node = document.createElement("div");
            node.className = "segment";
            const timeEl = document.createElement("div");
            timeEl.className = "seg-time";
            const origEl = document.createElement("div");
            origEl.className = "seg-original";
            const transEl = document.createElement("div");
            transEl.className = "seg-translation";
            node.append(timeEl, origEl, transEl);
            node._refs = { timeEl, origEl, transEl };
            segmentNodes.set(seg.id, node);
            transcript.appendChild(node);
        }

        const { timeEl, origEl, transEl } = node._refs;
        timeEl.textContent = seg.time || "";
        timeEl.classList.toggle("hidden", !seg.time);

        origEl.classList.toggle("primary", !seg.translating);
        if (origLine.empty) {
            origEl.classList.add("hidden");
        } else {
            origEl.classList.remove("hidden");
            setLineContent(origEl, origLine);
        }

        if (transLine.empty) {
            transEl.classList.add("hidden");
        } else {
            transEl.classList.remove("hidden");
            setLineContent(transEl, transLine);
        }

        if (following) scrollToEnd();
    }

    function dropSegment(id) {
        const node = segmentNodes.get(id);
        if (node) {
            node.remove();
            segmentNodes.delete(id);
        }
        if (segmentNodes.size === 0) {
            hint.classList.remove("hidden");
        }
    }

    function clearTranscript() {
        for (const node of segmentNodes.values()) node.remove();
        segmentNodes.clear();
        hint.classList.remove("hidden");
        following = true;
        jumpBtn.classList.add("hidden");
    }

    function showUpdateModal(release) {
        modalVersions.textContent = `Phiên bản hiện tại: ${appVersion}\nPhiên bản mới: ${release.version}`;
        if (release.notes) {
            const clipped = release.notes.length > 600 ? release.notes.slice(0, 600) + "..." : release.notes;
            modalNotes.textContent = clipped;
            modalNotes.classList.remove("hidden");
        } else {
            modalNotes.classList.add("hidden");
        }

        const targetUrl = release.downloadUrl || release.htmlUrl;
        modalDownloadBtn.onclick = () => {
            if (targetUrl) api().OpenURL(targetUrl);
            updateModal.classList.add("hidden");
        };
        if (release.htmlUrl && release.downloadUrl) {
            modalGithubBtn.classList.remove("hidden");
            modalGithubBtn.onclick = () => {
                api().OpenURL(release.htmlUrl);
                updateModal.classList.add("hidden");
            };
        } else {
            modalGithubBtn.classList.add("hidden");
        }
        updateModal.classList.remove("hidden");
    }

    async function checkUpdate(manual) {
        if (manual) {
            updateBtn.disabled = true;
            setStatus("Đang kiểm tra cập nhật...", "amber");
        }
        try {
            const release = await api().CheckUpdate();
            if (release) {
                if (manual) setStatus(`Có bản mới ${release.version}`, "green");
                showUpdateModal(release);
            } else if (manual) {
                setStatus(`Bạn đang dùng bản mới nhất (${appVersion})`, "faint");
            }
        } catch (err) {
            if (manual) setStatus(`Lỗi cập nhật: ${err}`, "red");
        } finally {
            if (manual) updateBtn.disabled = false;
        }
    }

    async function startTinyASRFlow() {
        const lang = sourceLang.value || "vi";
        const target = targetLang.value;
        const geminiKey = geminiKeyInput.value.trim();

        if (target && !geminiKey) {
            setStatus("Hãy nhập Gemini API key để dịch, hoặc chọn Không dịch", "red");
            keyRow.classList.remove("hidden");
            geminiKeyInput.focus();
            return;
        }
        keyRow.classList.add("hidden");

        tinyStarting = true;
        tinyCancelled = false;
        let info;
        try {
            info = await api().PrepareTinyASR(lang, preferRelaxedSimd);
        } catch (_) {
            tinyStarting = false;
            return;
        }
        if (tinyCancelled) {
            tinyStarting = false;
            await api().FinishTinyASR("");
            return;
        }
        try {
            await startTinyWorkerSession(info);
        } catch (err) {
            if (err && err.code === "WASM_UNSUPPORTED" && preferRelaxedSimd) {
                preferRelaxedSimd = false;
                try {
                    const fallbackInfo = await api().PrepareTinyASR(lang, false);
                    if (tinyCancelled) {
                        tinyStarting = false;
                        await api().FinishTinyASR("");
                        return;
                    }
                    await startTinyWorkerSession(fallbackInfo);
                } catch (fallbackErr) {
                    tinyStarting = false;
                    await api().FinishTinyASR(`Không nạp được TinyASR: ${fallbackErr.message || fallbackErr}`);
                    return;
                }
            } else {
                tinyStarting = false;
                await api().FinishTinyASR(`Không nạp được TinyASR: ${err.message || err}`);
                return;
            }
        }
        tinyStarting = false;
        if (tinyCancelled) {
            if (tinyWorker) tinyWorker.postMessage({ type: "abort" });
            await api().FinishTinyASR("");
            return;
        }
        try {
            await api().StartTinyASR(selectedSource, lang, target, geminiKey);
        } catch (_) {
            if (tinyWorker) tinyWorker.postMessage({ type: "abort" });
        }
    }

    keyBtn.addEventListener("click", () => {
        keyRow.classList.toggle("hidden");
        if (!keyRow.classList.contains("hidden")) {
            if (selectedEngine === "tinyasr") geminiKeyInput.focus();
            else keyInput.focus();
        }
    });

    updateBtn.addEventListener("click", () => checkUpdate(true));
    modalCloseBtn.addEventListener("click", () => updateModal.classList.add("hidden"));
    updateModal.addEventListener("click", (e) => {
        if (e.target === updateModal) updateModal.classList.add("hidden");
    });

    startBtn.addEventListener("click", async () => {
        if (running) {
            if (tinyStarting) tinyCancelled = true;
            await api().Stop();
            return;
        }
        if (selectedEngine === "tinyasr") {
            await startTinyASRFlow();
            return;
        }
        const key = keyInput.value.trim();
        const geminiKey = geminiKeyInput.value.trim();
        const target = targetLang.value;
        const useGemini = target !== "" && selectedTranslator === "gemini";

        if (!key) {
            setStatus("Hãy nhập Soniox API key", "red");
            keyRow.classList.remove("hidden");
            keyInput.focus();
            return;
        }
        if (useGemini && !geminiKey) {
            setStatus("Hãy nhập Gemini API key để dịch bằng Gemini", "red");
            keyRow.classList.remove("hidden");
            geminiKeyInput.focus();
            return;
        }
        keyRow.classList.add("hidden");
        try {
            await api().Start(key, geminiKey, selectedSource, sourceLang.value, target, selectedTranslator);
        } catch (_) {
            // Trạng thái lỗi đã được backend phát qua sự kiện status
        }
    });

    clearBtn.addEventListener("click", () => api().Clear());
    sessionsBtn.addEventListener("click", async () => {
        try {
            await api().OpenSessions();
        } catch (err) {
            setStatus(`Không mở được thư mục lưu: ${err}`, "red");
        }
    });
    errorLogBtn.addEventListener("click", async () => {
        try {
            await api().OpenErrorLog();
        } catch (err) {
            setStatus(`Không mở được log lỗi: ${err}`, "red");
        }
    });
    topmostSwitch.addEventListener("change", () => api().SetAlwaysOnTop(topmostSwitch.checked));
    targetLang.addEventListener("change", updateControlStates);

    transcript.addEventListener("scroll", () => {
        following = isNearBottom();
        jumpBtn.classList.toggle("hidden", following);
    });
    jumpBtn.addEventListener("click", () => {
        following = true;
        jumpBtn.classList.add("hidden");
        scrollToEnd();
    });

    async function init() {
        window.runtime.EventsOn("status", (ev) => setStatus(ev.text, ev.color));
        window.runtime.EventsOn("session:state", (ev) => {
            running = !!ev.running;
            stopping = !!ev.stopping;
            updateControlStates();
        });
        window.runtime.EventsOn("transcript:segment", renderSegment);
        window.runtime.EventsOn("transcript:drop", dropSegment);
        window.runtime.EventsOn("transcript:clear", clearTranscript);
        window.runtime.EventsOn("tinyasr:audio", (b64) => {
            if (tinyWorker && b64) tinyWorker.postMessage({ type: "audio", b64 });
        });
        window.runtime.EventsOn("tinyasr:stop", () => {
            if (tinyWorker) tinyWorker.postMessage({ type: "stop" });
            else api().FinishTinyASR("").catch(() => {});
        });
        window.runtime.EventsOn("tinyasr:abort", () => {
            if (tinyWorker) tinyWorker.postMessage({ type: "abort" });
        });

        const state = await api().GetInitState();
        appVersion = state.version;
        twoWayValue = state.twoWayValue;
        keyInput.value = state.apiKey || "";
        geminiKeyInput.value = state.geminiApiKey || "";
        if (!keyInput.value && !geminiKeyInput.value) keyRow.classList.remove("hidden");

        populateSegmented(enginePicker, state.engines, selectedEngine, onEngineChange);
        populateSegmented(translatorPicker, state.translators, selectedTranslator, onTranslatorChange);
        populateSegmented(sourcePicker, state.sources, selectedSource, (val) => {
            selectedSource = val;
        });
        populateSelect(sourceLang, state.sourceLanguages, "");
        populateSelect(targetLang, state.targetLanguages, state.twoWayValue);
        updateControlStates();

        checkUpdate(false);
    }

    window.addEventListener("error", (ev) => {
        if (window.go && window.go.main && window.go.main.App) {
            api().LogClientError("ui", ev.message || "Uncaught error").catch(() => {});
        }
    });
    window.addEventListener("unhandledrejection", (ev) => {
        if (window.go && window.go.main && window.go.main.App) {
            const msg = ev.reason && ev.reason.message ? ev.reason.message : String(ev.reason);
            api().LogClientError("ui-promise", msg).catch(() => {});
        }
    });

    window.addEventListener("DOMContentLoaded", () => {
        init().catch((err) => {
            setStatus(`Lỗi khởi tạo: ${err}`, "red");
            if (window.go && window.go.main && window.go.main.App) {
                api().LogClientError("init", String(err)).catch(() => {});
            }
        });
    });
})();
