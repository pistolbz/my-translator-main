// TinyASR WebAssembly Worker: chạy nhận dạng giọng nói offline 100% trong WebView2.
let ex = null;
let MEM = null;
let loadedWasmFile = null;
let vadBytes = null;
const models = Object.create(null); // modelFile -> tinyasr_models pointer
let session = 0;

const BEAM = 0; // mặc định thư viện (beam width = 4) cho độ chính xác tốt hơn trên CPU máy tính
const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

function mem() {
    return new Uint8Array(MEM.buffer);
}

function readCStr(ptr) {
    if (!ptr) return "";
    const m = mem();
    let end = ptr;
    while (m[end] !== 0) end++;
    return textDecoder.decode(m.subarray(ptr, end));
}

function putBytes(bytes) {
    const ptr = ex.tinyasr_alloc(bytes.length);
    mem().set(bytes, ptr);
    return [ptr, bytes.length];
}

function putCStr(s) {
    return putBytes(textEncoder.encode((s || "") + "\0"));
}

function freePair(pair) {
    ex.tinyasr_dealloc(pair[0], pair[1]);
}

function decodePCM16Base64ToFloat32(b64) {
    const bin = atob(b64);
    const sampleCount = bin.length >> 1;
    const raw = new Uint8Array(sampleCount * 2);
    for (let i = 0; i < raw.length; i++) {
        raw[i] = bin.charCodeAt(i);
    }
    const view = new DataView(raw.buffer);
    const floats = new Float32Array(sampleCount);
    for (let i = 0; i < sampleCount; i++) {
        floats[i] = view.getInt16(i * 2, true) / 32768.0;
    }
    return floats;
}

function pushFloat32(samples) {
    if (!session || samples.length === 0) return "";
    const byteLen = samples.length * 4;
    const ptr = ex.tinyasr_alloc(byteLen);
    new Float32Array(MEM.buffer, ptr, samples.length).set(samples);
    try {
        return readCStr(ex.tinyasr_session_push(session, ptr, samples.length));
    } finally {
        ex.tinyasr_dealloc(ptr, byteLen);
    }
}

async function fetchLocalModel(filename) {
    const resp = await fetch(`/local-models/${encodeURIComponent(filename)}`);
    if (!resp.ok) {
        throw new Error(`Không đọc được file local ${filename} (HTTP ${resp.status})`);
    }
    return new Uint8Array(await resp.arrayBuffer());
}

async function ensureEngine(wasmFile, vadFile) {
    if (ex && loadedWasmFile === wasmFile && vadBytes) return;
    const [wasmBytes, vad] = await Promise.all([
        fetchLocalModel(wasmFile),
        fetchLocalModel(vadFile),
    ]);
    if (!WebAssembly.validate(wasmBytes)) {
        const err = new Error("WASM_UNSUPPORTED");
        err.code = "WASM_UNSUPPORTED";
        throw err;
    }
    const now = () => performance.now() / 1000;
    const instance = new WebAssembly.Instance(new WebAssembly.Module(wasmBytes), { env: { now } });
    ex = instance.exports;
    MEM = ex.memory;
    loadedWasmFile = wasmFile;
    vadBytes = vad;
    for (const k of Object.keys(models)) delete models[k];
    session = 0;
}

async function ensureModel(modelFile) {
    if (models[modelFile]) return models[modelFile];
    const modelBytes = await fetchLocalModel(modelFile);
    const mPair = putBytes(modelBytes);
    const vPair = putBytes(vadBytes);
    const errPtr = ex.tinyasr_alloc(256);
    mem()[errPtr] = 0;
    const ptr = ex.tinyasr_load(mPair[0], mPair[1], vPair[0], vPair[1], errPtr, 256);
    freePair(mPair);
    freePair(vPair);
    const errMsg = readCStr(errPtr);
    ex.tinyasr_dealloc(errPtr, 256);
    if (!ptr) {
        throw new Error(errMsg || `Không nạp được model ${modelFile}`);
    }
    models[modelFile] = ptr;
    return ptr;
}

function freeSession() {
    if (session && ex) {
        ex.tinyasr_session_free(session);
        session = 0;
    }
}

function startSession(modelPtr, langCode) {
    freeSession();
    const lPair = putCStr(langCode);
    const errPtr = ex.tinyasr_alloc(512);
    mem()[errPtr] = 0;
    const ptr = ex.tinyasr_session_new(modelPtr, lPair[0], ex.tinyasr_clock(), BEAM, 0, errPtr, 512);
    freePair(lPair);
    const errMsg = readCStr(errPtr);
    ex.tinyasr_dealloc(errPtr, 512);
    if (!ptr) {
        throw new Error(errMsg || `Không khởi tạo được phiên TinyASR (${langCode})`);
    }
    session = ptr;
}

onmessage = async (ev) => {
    const msg = ev.data;
    try {
        switch (msg.type) {
            case "start": {
                await ensureEngine(msg.wasmFile, msg.vadFile);
                const modelPtr = await ensureModel(msg.modelFile);
                startSession(modelPtr, msg.langCode);
                postMessage({ type: "started", reqId: msg.reqId });
                break;
            }
            case "audio": {
                if (!session) return;
                const floats = decodePCM16Base64ToFloat32(msg.b64);
                const events = pushFloat32(floats);
                if (events && events !== "[]") {
                    postMessage({ type: "events", events });
                }
                break;
            }
            case "stop": {
                let events = "";
                if (session && ex) {
                    events = readCStr(ex.tinyasr_session_finish(session));
                    ex.tinyasr_session_free(session);
                    session = 0;
                }
                postMessage({ type: "finished", events });
                break;
            }
            case "abort": {
                freeSession();
                break;
            }
        }
    } catch (err) {
        postMessage({
            type: "error",
            reqId: msg.reqId,
            code: err && err.code ? err.code : "",
            message: err && err.message ? err.message : String(err),
        });
    }
};
