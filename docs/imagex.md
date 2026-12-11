# 图片处理

`imagex` 提供上传图片的安全解码、缩放、缩略图、裁剪与编码，适合头像、商品图、
聊天图片等场景。仅使用 Go 标准库，支持 JPEG/PNG/GIF。

## 安全解码

```go
img, format, err := imagex.Decode(file, imagex.Limits{
    MaxPixels: 20_000_000, // 2000 万像素
    MaxWidth:  10000,
    MaxHeight: 10000,
})
```

- 先 `DecodeConfig` 校验宽高/像素数，再完整解码，防止压缩炸弹；
- 默认限制 5000 万像素、单边 20000；
- 支持 `DecodeFile(path, limits)`；
- 返回实际格式名（`jpeg`/`png`/`gif`）。

## 缩放

```go
// 完整放入 200x200，多余区域透明
avatar, err := imagex.Resize(img, 200, 200, imagex.FitContain)

// 铺满 200x200，超出部分居中裁剪
cover, err := imagex.Resize(img, 200, 200, imagex.FitCover)

// 拉伸到 200x200
exact, err := imagex.Resize(img, 200, 200, imagex.FitExact)
```

- 双线性插值，保持透明通道；
- `FitContain` 输出目标尺寸的画布，空白透明；
- `FitCover` 适合头像/封面，不产生空白；
- 目标像素数超过 5000 万返回 `ErrTooLarge`，单边超过 20000 返回 `ErrInvalidSize`。

缩略图：

```go
thumb, err := imagex.Thumbnail(img, 320) // 最长边 320
```

图片本身小于目标尺寸时原样返回（不复制），调用方不要修改返回对象。

## 裁剪

```go
cropped, err := imagex.Crop(img, image.Rect(10, 10, 210, 210))
```

裁剪区域必须完全位于原图内且非空，返回独立 RGBA 图片。

## 编码

```go
data, err := imagex.EncodeBytes(img, imagex.EncodeOptions{
    Format:  "jpeg", // jpeg/jpg/png/gif
    Quality: 85,     // 仅 JPEG 生效，1-100，默认 85
})
```

也可以写入 `io.Writer`：

```go
err := imagex.Encode(dst, img, imagex.EncodeOptions{Format: "png"})
```

- JPEG 不支持透明，透明区域会与黑色混合，头像类建议 PNG 或先铺白底；
- 重新编码会丢失 EXIF/ICC 等元数据，也不会自动应用 EXIF 方向；
- 需要 WebP/AVIF、智能裁剪、水印或高质量重采样时，建议接入专门图像库/服务。

## 上传处理示例

```go
func (h *Handler) UploadAvatar(c *httpx.Ctx) error {
    file, header, err := c.R.FormFile("avatar")
    if err != nil {
        return errorsx.New(errorsx.CodeBadRequest, "avatar required")
    }
    defer file.Close()

    img, _, err := imagex.Decode(file, imagex.Limits{MaxPixels: 20_000_000})
    if err != nil {
        return errorsx.Wrap(err, errorsx.CodeBadRequest, "invalid image")
    }
    thumb, err := imagex.Resize(img, 256, 256, imagex.FitCover)
    if err != nil {
        return err
    }
    data, err := imagex.EncodeBytes(thumb, imagex.EncodeOptions{Format: "jpeg", Quality: 85})
    if err != nil {
        return err
    }
    obj, err := h.Files.Put(c.R.Context(), "avatars/"+uuid.NewString()+".jpg", bytes.NewReader(data), int64(len(data)))
    if err != nil {
        return err
    }
    return c.OK(obj)
}
```

## 边界与建议

- 图片解码/缩放是 CPU/内存密集型操作，大图建议放在 Worker 异步处理；
- 上传入口先限制请求体大小（`httpx.BindOptions.MaxBodyBytes` 或 `http.MaxBytesReader`）
  与像素数；
- 不信任客户端扩展名/MIME，使用 `imagex.Decode` 返回的实际格式；
- 生成的文件名使用随机 ID，保留原图与缩略图时注意存储成本；
- 对外提供图片前结合鉴权/签名 URL，避免私有图片被直接访问。
