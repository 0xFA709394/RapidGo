package pdf

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
)

// 默认图片像素上限，避免解压炸弹。
const defaultMaxImagePixels = 50_000_000

// Image 是可嵌入 PDF 的 JPEG/PNG 图片。
type Image struct {
	format     string
	width      int
	height     int
	colorSpace string
	decode     bool // CMYK JPEG 需要 /Decode
	raw        []byte
	rgb        []byte
	alpha      []byte
}

// Width 返回图片宽度。
func (i *Image) Width() int { return i.width }

// Height 返回图片高度。
func (i *Image) Height() int { return i.height }

// LoadImage 解析 JPEG 或 PNG；超过 5000 万像素返回错误。
func LoadImage(data []byte) (*Image, error) {
	if len(data) == 0 {
		return nil, errors.New("pdf: empty image data")
	}
	if _, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		switch format {
		case "jpeg":
			return loadJPEG(data)
		case "png":
			return loadPNG(data)
		default:
			return nil, fmt.Errorf("pdf: unsupported image format %q (jpeg/png)", format)
		}
	}
	return nil, errors.New("pdf: unsupported or invalid image")
}

// LoadImageFile 从文件加载图片。
func LoadImageFile(path string) (*Image, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("pdf: read image: %w", err)
	}
	return LoadImage(data)
}

func checkImageSize(width, height int) error {
	if width <= 0 || height <= 0 {
		return errors.New("pdf: invalid image dimensions")
	}
	if int64(width)*int64(height) > defaultMaxImagePixels {
		return fmt.Errorf("pdf: image %dx%d exceeds pixel limit", width, height)
	}
	return nil
}

func loadJPEG(data []byte) (*Image, error) {
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("pdf: decode jpeg config: %w", err)
	}
	if err := checkImageSize(config.Width, config.Height); err != nil {
		return nil, err
	}
	img := &Image{format: "jpeg", width: config.Width, height: config.Height,
		colorSpace: "/DeviceRGB", raw: append([]byte(nil), data...)}
	switch config.ColorModel {
	case color.GrayModel:
		img.colorSpace = "/DeviceGray"
	case color.CMYKModel:
		img.colorSpace = "/DeviceCMYK"
		img.decode = true
	}
	return img, nil
}

func loadPNG(data []byte) (*Image, error) {
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("pdf: decode png: %w", err)
	}
	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if err := checkImageSize(width, height); err != nil {
		return nil, err
	}
	rgb := make([]byte, 0, width*height*3)
	alpha := make([]byte, 0, width*height)
	hasAlpha := false
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
			rgb = append(rgb, c.R, c.G, c.B)
			alpha = append(alpha, c.A)
			if c.A != 255 {
				hasAlpha = true
			}
		}
	}
	img := &Image{format: "png", width: width, height: height, colorSpace: "/DeviceRGB", rgb: rgb}
	if hasAlpha {
		img.alpha = alpha
	}
	return img, nil
}

func deflate(data []byte) []byte {
	var out bytes.Buffer
	zw := zlib.NewWriter(&out)
	_, _ = zw.Write(data)
	_ = zw.Close()
	return out.Bytes()
}
