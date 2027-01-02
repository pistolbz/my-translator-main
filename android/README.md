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

## Cập nhật từ GitHub Releases

App tự kiểm tra bản mới trên `pistolbz/my-translator-main` tối đa mỗi 6 giờ khi mở app, và có nút **Cập nhật** ở góc trên để kiểm tra thủ công. Khi có release mới hơn `versionName` kèm file `.apk`, app sẽ tải trực tiếp và mở hộp thoại cài đặt của Android (cần cho phép cài ứng dụng từ nguồn này ở lần đầu).

Khi tạo release mới trên GitHub:

1. Tăng `versionName` (và `versionCode`) trong `app/build.gradle.kts`, khớp với tag của release (ví dụ `1.1.0` hoặc `v1.1.0`).
2. Build bằng cùng keystore/debug key với bản đang cài để Android cho phép cập nhật đè.
3. Đính kèm file `.apk` (nếu có nhiều APK, app ưu tiên file có chữ `release` trong tên).

## Build

### Tự động qua GitHub Actions (không cần cài Android SDK)

Push tag dạng `v1.1.2` (hoặc chạy thủ công workflow **Build & Release** trên GitHub) sẽ tự động chạy unit test, ký APK bằng release keystore trong GitHub Secrets và đính kèm `MyTranslator_vX.X.apk` (cùng `MyTranslator_vX.X.exe`) lên GitHub Release.

### Build cục bộ

Cần JDK 21 (hoặc 17) và Android SDK (platform 36). Trong thư mục này:

```bat
build.bat
```

(Hoặc `build.bat 1.1` để ghi đè tên phiên bản khi xuất file; script sẽ chạy `gradlew assembleRelease` và chép APK ra `..\releases\MyTranslator_v<version>.apk`.) Bản này ký bằng debug key trên máy build, nên muốn cập nhật đè lên bản cũ thì phải build trên cùng máy.

Test client với Soniox thật: đặt biến môi trường `SONIOX_API_KEY` và `TEST_PCM` (file PCM 16 kHz mono) rồi chạy `gradlew testDebugUnitTest`.
