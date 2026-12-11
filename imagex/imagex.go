// Package imagex 提供图片解码限制、缩放/裁剪与编码，
// 适合头像、缩略图和上传图片处理。
package imagex

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"strings"
)

var (
	// ErrInvalidImage 表示图片数据无法解码。
	ErrInvalidImage = errors.New("imagex: invalid image")
	// ErrTooLarge 表示图片像素/尺寸超过限制。
	ErrTooLarge = errors.New("imagex: image too large")
	// ErrInvalidSize 表示目标尺寸或裁剪区域非法。
	ErrInvalidSize = errors.New("imagex: invalid size")
	// ErrUnsupportedFormat 表示不支持的编码格式。
	ErrUnsupportedFormat = errors.New("imagex: unsupported format")
)

// Limits 限制解码图片的像素和边长，防止压缩炸弹。
type Limits struct {
	MaxPixels int64
	MaxWidth  int
	MaxHeight int
}

// DefaultLimits 默认 5000 万像素、单边 20000。
func DefaultLimits() Limits {
	return Limits{MaxPixels: 50_000_000, MaxWidth: 20000, MaxHeight: 20000}
}

// FitMode 控制缩放时如何适配目标尺寸。
type FitMode int

const (
	// FitContain 保持宽高比完整放入目标框，空白区域透明。
	FitContain FitMode = iota
	// FitCover 保持宽高比铺满目标框，超出部分居中裁剪。
	FitCover
	// FitExact 拉伸到目标尺寸，不保持宽高比。
	FitExact
)

// Decode 解码 PNG/JPEG/GIF，并在解码前校验尺寸限制。
func Decode(r io.Reader, limits Limits) (image.Image, string, error) {
	if r == nil {
		return nil, "", fmt.Errorf("%w: nil reader", ErrInvalidImage)
	}
	limits = normalizeLimits(limits)
	// DecodeConfig 可能预读超过头部的数据，用 TeeReader 捕获已读前缀，
	// 再与剩余流拼接交给 Decode，避免流式 Reader 无法回退的问题。
	var prefix bytes.Buffer
	tee := io.TeeReader(r, &prefix)
	config, format, err := image.DecodeConfig(bufio.NewReader(tee))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	if config.Width <= 0 || config.Height <= 0 {
		return nil, "", fmt.Errorf("%w: invalid dimensions", ErrInvalidImage)
	}
	if int64(config.Width) > int64(limits.MaxWidth) || int64(config.Height) > int64(limits.MaxHeight) ||
		int64(config.Width)*int64(config.Height) > limits.MaxPixels {
		return nil, "", fmt.Errorf("%w: %dx%d exceeds limits", ErrTooLarge, config.Width, config.Height)
	}
	img, actualFormat, err := image.Decode(io.MultiReader(bytes.NewReader(prefix.Bytes()), r))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	bounds := img.Bounds()
	if int64(bounds.Dx())*int64(bounds.Dy()) > limits.MaxPixels {
		return nil, "", fmt.Errorf("%w: decoded pixels exceed limits", ErrTooLarge)
	}
	if actualFormat != "" {
		format = actualFormat
	}
	return img, format, nil
}

// DecodeFile 读取并解码图片文件。
func DecodeFile(path string, limits Limits) (image.Image, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, "", fmt.Errorf("imagex: open %s: %w", path, err)
	}
	defer file.Close()
	return Decode(file, limits)
}

// Resize 按目标尺寸与适配模式缩放图片，使用双线性插值。
func Resize(src image.Image, width, height int, mode FitMode) (image.Image, error) {
	if src == nil {
		return nil, fmt.Errorf("%w: nil image", ErrInvalidImage)
	}
	if width <= 0 || height <= 0 || width > 20000 || height > 20000 {
		return nil, fmt.Errorf("%w: target %dx%d", ErrInvalidSize, width, height)
	}
	if mode != FitContain && mode != FitCover && mode != FitExact {
		return nil, fmt.Errorf("%w: unknown fit mode", ErrInvalidSize)
	}
	if int64(width)*int64(height) > DefaultLimits().MaxPixels {
		return nil, fmt.Errorf("%w: target %dx%d pixels", ErrTooLarge, width, height)
	}
	srcBounds := src.Bounds()
	sw, sh := srcBounds.Dx(), srcBounds.Dy()
	if sw <= 0 || sh <= 0 {
		return nil, fmt.Errorf("%w: empty source image", ErrInvalidImage)
	}

	scaleX := float64(width) / float64(sw)
	scaleY := float64(height) / float64(sh)
	offsetX, offsetY := 0.0, 0.0
	renderW, renderH := float64(width), float64(height)
	switch mode {
	case FitContain:
		scale := math.Min(scaleX, scaleY)
		scaleX, scaleY = scale, scale
		renderW, renderH = float64(sw)*scale, float64(sh)*scale
		offsetX = (float64(width) - renderW) / 2
		offsetY = (float64(height) - renderH) / 2
	case FitCover:
		scale := math.Max(scaleX, scaleY)
		scaleX, scaleY = scale, scale
		renderW, renderH = float64(sw)*scale, float64(sh)*scale
		offsetX = (float64(width) - renderW) / 2
		offsetY = (float64(height) - renderH) / 2
	}

	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if mode == FitContain {
				fx, fy := float64(x)+0.5, float64(y)+0.5
				if fx < offsetX || fx >= offsetX+renderW || fy < offsetY || fy >= offsetY+renderH {
					continue
				}
			}
			sx := (float64(x)-offsetX+0.5)/scaleX - 0.5
			sy := (float64(y)-offsetY+0.5)/scaleY - 0.5
			sx += float64(srcBounds.Min.X)
			sy += float64(srcBounds.Min.Y)
			dst.SetRGBA(x, y, bilinear(src, sx, sy))
		}
	}
	return dst, nil
}

// Thumbnail 生成最长边为 max 的缩略图；图片本身较小时原样返回。
func Thumbnail(src image.Image, max int) (image.Image, error) {
	if src == nil {
		return nil, fmt.Errorf("%w: nil image", ErrInvalidImage)
	}
	if max <= 0 || max > 20000 {
		return nil, fmt.Errorf("%w: thumbnail size %d", ErrInvalidSize, max)
	}
	bounds := src.Bounds()
	sw, sh := bounds.Dx(), bounds.Dy()
	if sw <= max && sh <= max {
		return src, nil
	}
	if sw >= sh {
		height := int(math.Round(float64(sh) * float64(max) / float64(sw)))
		if height < 1 {
			height = 1
		}
		return Resize(src, max, height, FitExact)
	}
	width := int(math.Round(float64(sw) * float64(max) / float64(sh)))
	if width < 1 {
		width = 1
	}
	return Resize(src, width, max, FitExact)
}

// Crop 裁剪指定区域并返回独立图片。
func Crop(src image.Image, rect image.Rectangle) (image.Image, error) {
	if src == nil {
		return nil, fmt.Errorf("%w: nil image", ErrInvalidImage)
	}
	if rect.Empty() || !rect.In(src.Bounds()) {
		return nil, fmt.Errorf("%w: crop rectangle outside image", ErrInvalidSize)
	}
	dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(dst, dst.Bounds(), src, rect.Min, draw.Src)
	return dst, nil
}

// EncodeOptions 配置编码。
type EncodeOptions struct {
	Format  string // jpeg/png/gif
	Quality int    // JPEG 质量 1-100，默认 85
}

// Encode 按格式编码图片。
func Encode(w io.Writer, img image.Image, opts EncodeOptions) error {
	if w == nil || img == nil {
		return fmt.Errorf("%w: writer and image required", ErrInvalidImage)
	}
	format := strings.ToLower(strings.TrimSpace(opts.Format))
	switch format {
	case "jpg", "jpeg":
		quality := opts.Quality
		if quality <= 0 {
			quality = 85
		}
		if quality > 100 {
			quality = 100
		}
		return jpeg.Encode(w, img, &jpeg.Options{Quality: quality})
	case "png":
		return png.Encode(w, img)
	case "gif":
		return gif.Encode(w, img, nil)
	default:
		return fmt.Errorf("%w: %q", ErrUnsupportedFormat, opts.Format)
	}
}

// EncodeBytes 编码为字节切片。
func EncodeBytes(img image.Image, opts EncodeOptions) ([]byte, error) {
	var out bytes.Buffer
	if err := Encode(&out, img, opts); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func normalizeLimits(limits Limits) Limits {
	defaults := DefaultLimits()
	if limits.MaxPixels <= 0 {
		limits.MaxPixels = defaults.MaxPixels
	}
	if limits.MaxWidth <= 0 {
		limits.MaxWidth = defaults.MaxWidth
	}
	if limits.MaxHeight <= 0 {
		limits.MaxHeight = defaults.MaxHeight
	}
	return limits
}

// bilinear 在 (sx, sy) 处双线性采样；坐标可越界，内部会夹取。
func bilinear(img image.Image, sx, sy float64) color.RGBA {
	bounds := img.Bounds()
	maxX := float64(bounds.Max.X - 1)
	maxY := float64(bounds.Max.Y - 1)
	if sx < float64(bounds.Min.X) {
		sx = float64(bounds.Min.X)
	}
	if sy < float64(bounds.Min.Y) {
		sy = float64(bounds.Min.Y)
	}
	if sx > maxX {
		sx = maxX
	}
	if sy > maxY {
		sy = maxY
	}
	x0 := int(math.Floor(sx))
	y0 := int(math.Floor(sy))
	x1 := x0 + 1
	y1 := y0 + 1
	if x1 > bounds.Max.X-1 {
		x1 = bounds.Max.X - 1
	}
	if y1 > bounds.Max.Y-1 {
		y1 = bounds.Max.Y - 1
	}
	wx := sx - float64(x0)
	wy := sy - float64(y0)
	r00, g00, b00, a00 := img.At(x0, y0).RGBA()
	r10, g10, b10, a10 := img.At(x1, y0).RGBA()
	r01, g01, b01, a01 := img.At(x0, y1).RGBA()
	r11, g11, b11, a11 := img.At(x1, y1).RGBA()
	blend := func(v00, v10, v01, v11 uint32) uint8 {
		top := float64(v00)*(1-wx) + float64(v10)*wx
		bottom := float64(v01)*(1-wx) + float64(v11)*wx
		value := top*(1-wy) + bottom*wy
		if value < 0 {
			value = 0
		}
		if value > 65535 {
			value = 65535
		}
		return uint8(math.Round(value / 257))
	}
	return color.RGBA{
		R: blend(r00, r10, r01, r11),
		G: blend(g00, g10, g01, g11),
		B: blend(b00, b10, b01, b11),
		A: blend(a00, a10, a01, a11),
	}
}
