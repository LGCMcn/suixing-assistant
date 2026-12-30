package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"testing"
)

func TestInstallAssets(t *testing.T) {
	if err := check(os.DirFS("../../web")); err != nil {
		t.Fatal(err)
	}
}

func TestRejectInvalidManifest(t *testing.T) {
	data, err := os.ReadFile("../../web/manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkManifest(data); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"id": "/other", "start_url": "//example.invalid/", "scope": "/api/",
		"type": "image/jpeg", "src": "/other.png", "sizes": "1x1", "purpose": "monochrome",
	} {
		t.Run(key, func(t *testing.T) {
			var manifest map[string]any
			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}
			if _, ok := manifest[key]; ok {
				manifest[key] = value
			} else {
				manifest["icons"].([]any)[0].(map[string]any)[key] = value
			}
			invalid, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if checkManifest(invalid) == nil {
				t.Fatalf("错误声明被接受：%s=%q", key, value)
			}
		})
	}
}

func TestRejectInvalidPNG(t *testing.T) {
	data, err := os.ReadFile("../../web/icons/icon-maskable-512.png")
	if err != nil {
		t.Fatal(err)
	}
	if checkPNG(data, "192x192", true) == nil {
		t.Fatal("尺寸错误的图片被接受")
	}
	if checkPNG([]byte("text"), "512x512", true) == nil {
		t.Fatal("格式错误的图片被接受")
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		x, y  int
		pixel color.Color
	}{
		{"alpha", 200, 200, color.Transparent},
		{"background", 0, 0, color.Black},
		{"maskable", 50, 256, color.White},
		{"center", 256, 256, color.Black},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := image.NewNRGBA(src.Bounds())
			draw.Draw(img, img.Bounds(), src, image.Point{}, draw.Src)
			img.Set(tc.x, tc.y, tc.pixel)
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				t.Fatal(err)
			}
			if checkPNG(buf.Bytes(), "512x512", true) == nil {
				t.Fatal("含单个错误像素的图标被接受")
			}
		})
	}
}
