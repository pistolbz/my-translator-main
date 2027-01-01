# My Translator cho Android

Bản Kotlin native: chép lời và dịch theo thời gian thực bằng Soniox. Cần Android 10 trở lên.

## Cài đặt

Chép `MyTranslator.apk` sang điện thoại, mở file và cho phép cài từ nguồn này. Mở app, bấm **API key** để dán Soniox API key.

## Sử dụng

- **Micro**: thu giọng nói quanh máy.
- **Âm thanh máy**: thu âm thanh app khác đang phát. Android hỏi quyền chia sẻ mỗi lần bắt đầu, hãy chọn chia sẻ toàn bộ màn hình. Không thu được cuộc gọi, và app nào chặn thu âm thanh thì không có tiếng.
- **Ngôn ngữ nói** chỉ là gợi ý để nhận dạng chính xác hơn.
- **Dịch sang**: ngôn ngữ đích, **Không dịch**, hoặc **Anh ⇄ Việt** hai chiều tự nhận biết ngôn ngữ.

App vẫn chạy khi tắt màn hình, hãy dừng bằng nút **Dừng** hoặc từ thông báo. Mỗi phiên được ghi vào `Download/MyTranslator` ngay sau từng đoạn.

## Build

Cần JDK 17 và Android SDK (platform 36). Trong thư mục này:

```bat
gradlew assembleRelease
```

File ra ở `app/build/outputs/apk/release/`. Bản này ký bằng debug key trên máy build, nên muốn cập nhật đè lên bản cũ thì phải build trên cùng máy.

Test client với Soniox thật: đặt biến môi trường `SONIOX_API_KEY` và `TEST_PCM` (file PCM 16 kHz mono) rồi chạy `gradlew testDebugUnitTest`.
