# My Translator

App Windows chuyển giọng nói thành chữ và dịch theo thời gian thực bằng [Soniox](https://soniox.com).

## Sử dụng

1. Chạy `MyTranslator.exe`.
2. Bấm **API key** để nhập Soniox API key (lấy tại [console.soniox.com](https://console.soniox.com)). Key được lưu vào `%APPDATA%\MyTranslator\.env` (bản cũ lưu `.env` cạnh app sẽ được tự chuyển sang đây).
3. Chọn nguồn âm thanh:
   - **Micro**: micro mặc định của Windows.
   - **Âm thanh máy tính**: mọi âm thanh đang phát ra loa mặc định.
4. Chọn ngôn ngữ rồi bấm **Bắt đầu**:
   - **Ngôn ngữ nói**: gợi ý để nhận dạng chính xác hơn. Soniox vẫn nhận ra lời nói bằng ngôn ngữ khác.
   - **Dịch sang**: ngôn ngữ đích, hoặc **Không dịch** để chỉ chép lời. Chế độ **Anh ⇄ Việt** dịch hai chiều và tự nhận biết ngôn ngữ.

Soniox tính phí theo thời lượng stream và lượng chữ trả về, nên hãy bấm **Dừng** khi không dùng. Chọn **Không dịch** sẽ rẻ hơn.

Mỗi phiên được lưu thành một file `.txt` trong thư mục `sessions/` cạnh app, ghi ngay sau từng đoạn. Nút **Mở thư mục lưu** mở thư mục này. Nút **Xoá** chỉ xoá trên màn hình, không ảnh hưởng file đã lưu.

## Chạy từ source

Cần Python 3.12+.

```bat
pip install -r requirements.txt
python app.py
```

## Build file exe

```bat
build.bat
```

## Cấu trúc

| File | Vai trò |
| --- | --- |
| `app.py` | Giao diện và điều phối phiên chạy |
| `audio.py` | Thu âm qua WASAPI (micro hoặc loopback) |
| `soniox.py` | Kết nối WebSocket tới Soniox |
| `transcript.py` | Đoạn hội thoại và file lưu mỗi phiên |
| `android/` | Bản Android, xem [android/README.md](android/README.md) |
