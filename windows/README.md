# My Translator cho Windows

App Windows (Go + Wails / WebView2) chuyển giọng nói thành chữ và dịch theo thời gian thực bằng [Soniox](https://soniox.com).

## Sử dụng

1. Chạy `MyTranslator_vX.X.exe` (Windows 10/11 có sẵn WebView2 Runtime).
2. Chọn **STT**:
   - **Soniox (Cloud)**: nhận dạng đa ngôn ngữ độ chính xác cao. Cần nhập **Soniox API key** ([console.soniox.com](https://console.soniox.com)).
   - **TinyASR (Offline)**: model STT mã nguồn mở của Telegram — **miễn phí 100%, chạy offline trên CPU**. Lần đầu chọn ngôn ngữ, app tự tải gói model (~32–39 MB) vào `%APPDATA%\MyTranslator\models\`.
3. Chọn **Dịch sang** và **Dịch bằng**:
   - **Soniox**: dùng dịch tích hợp sẵn của Soniox (chỉ áp dụng khi STT là Soniox).
   - **Gemini**: dùng **Gemini API key** ([aistudio.google.com](https://aistudio.google.com), mặc định `gemini-3.5-flash-lite` với `thinkingLevel="minimal"` cho tốc độ nhanh nhất; có thể đổi bằng biến `GEMINI_MODEL` trong `%APPDATA%\MyTranslator\.env`). Áp dụng được cho **cả TinyASR lẫn Soniox** (khi ghép Soniox + Gemini, Soniox chỉ chép lời nên tiết kiệm phí hơn).
   - **Không dịch**: chỉ chép lời (khi dùng cùng TinyASR sẽ chạy offline 100%, không cần API key nào).
4. Cả `SONIOX_API_KEY` và `GEMINI_API_KEY` đều được lưu chung trong `%APPDATA%\MyTranslator\.env`.
5. Chọn nguồn âm thanh (**Micro** hoặc **Âm thanh máy tính**) rồi bấm **Bắt đầu**.

Soniox tính phí theo thời lượng stream và lượng chữ trả về, nên hãy bấm **Dừng** khi không dùng. Chọn **Không dịch** sẽ rẻ hơn.

Mỗi phiên được lưu thành một file `.txt` trong `%APPDATA%\MyTranslator\sessions\`, ghi ngay sau từng đoạn (bấm **Mở thư mục lưu** để mở nhanh). Mọi lỗi mạng/API/âm thanh/UI được ghi kèm thời gian vào `%APPDATA%\MyTranslator\error.log` (bấm **Log lỗi** để xem nhanh). Nút **Cập nhật** kiểm tra bản phát hành mới trên GitHub Releases.

## Build từ source

Chỉ cần cài **Go 1.23+** (không cần CGO/GCC, không cần Node.js, không bắt buộc cài Wails CLI).

```bat
cd windows
build.bat
```

Bạn cũng có thể truyền phiên bản trực tiếp, ví dụ `build.bat 1.1`. Hoặc chạy test:

```bat
cd windows
go test ./...
```

File thực thi sẽ được xuất ra thư mục `releases/` ở gốc project theo định dạng `releases\MyTranslator_v<version>.exe` (đã nằm trong `.gitignore` để tiện kiểm tra rồi up lên GitHub Releases). Nếu bạn có cài sẵn Wails CLI, cũng có thể dùng `wails dev` hoặc `wails build`.

## Cấu trúc

| File | Vai trò |
| --- | --- |
| `main.go` | Khởi tạo cửa sổ Wails (dark theme Windows) và nhúng `frontend/` |
| `app.go` | Điều phối phiên chạy và gắn hàm backend với giao diện |
| `audio_windows.go` | Thu âm WASAPI thuần Go (`go-wca`) cho micro và loopback |
| `audio_pcm.go` | Chuyển đổi định dạng WASAPI (float32/PCM16/24/32, đa kênh) sang PCM s16le mono |
| `soniox.go` | Kết nối WebSocket tới Soniox, keepalive và tự kết nối lại |
| `transcript.go` | Đoạn hội thoại và ghi log từng phiên |
| `config.go` | Đọc/lưu API key vào `%APPDATA%\MyTranslator\.env` và chọn thư mục `sessions/` |
| `updater.go` | Kiểm tra bản phát hành mới trên GitHub Releases |
| `frontend/` | Giao diện HTML/CSS/JS thuần (không cần Node/bundler) |
| `build.bat` | Script build ra 1 file `MyTranslator.exe` duy nhất |
