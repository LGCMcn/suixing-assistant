// 在仓库根目录执行 go run -p 2 ./qa/install。仅读取 web 中的安装资源。
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strings"
)

type icon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose"`
}

var android = []icon{
	{"/icons/icon-192.png", "192x192", "image/png", "any"},
	{"/icons/icon-512.png", "512x512", "image/png", "any"},
	{"/icons/icon-maskable-512.png", "512x512", "image/png", "maskable"},
}

func checkManifest(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for key, want := range map[string]string{
		"name": "随行助手", "short_name": "随行助手", "lang": "zh-CN",
		"id": "/", "start_url": "/", "scope": "/", "display": "standalone",
		"theme_color": "#0b685a", "background_color": "#f8faf9",
	} {
		var value string
		if json.Unmarshal(fields[key], &value) != nil || value != want {
			return fmt.Errorf("%s 应为 %q", key, want)
		}
	}
	var icons []icon
	if err := json.Unmarshal(fields["icons"], &icons); err != nil {
		return fmt.Errorf("icons: %w", err)
	}
	if len(icons) != len(android) {
		return fmt.Errorf("需要 %d 个 Android 图标", len(android))
	}
	for _, want := range android {
		if !slices.Contains(icons, want) {
			return fmt.Errorf("缺少或声明错误：%s %s %s %s", want.Src, want.Sizes, want.Type, want.Purpose)
		}
	}
	return nil
}

func near(channel, want uint32) bool {
	value := channel >> 8
	return value >= want-1 && value <= want+1
}

func checkPNG(data []byte, sizes string, maskable bool) error {
	if mime := http.DetectContentType(data); mime != "image/png" {
		return fmt.Errorf("文件类型 %s，应为 image/png", mime)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if fmt.Sprintf("%dx%d", w, h) != sizes {
		return fmt.Errorf("实际 %dx%d，应为 %s", w, h, sizes)
	}
	// 普通版留 5% 边距，自适应版留 10%。圆外只允许底色和栅格化产生的单级色差。
	radius := 0.45 * float64(w)
	if maskable {
		radius = 0.40 * float64(w)
	}
	for y := range h {
		for x := range w {
			r, g, b, a := img.At(x, y).RGBA()
			if a != 0xffff {
				return fmt.Errorf("(%d,%d) 像素不透明度不足", x, y)
			}
			dx, dy := float64(x)+0.5-float64(w)/2, float64(y)+0.5-float64(h)/2
			if dx*dx+dy*dy > radius*radius && !(near(r, 0x0b) && near(g, 0x68) && near(b, 0x5a)) {
				return fmt.Errorf("(%d,%d) 安全圆外应为标志底色 #0b685a", x, y)
			}
		}
	}
	if color.RGBAModel.Convert(img.At(w/2, h/2)) != (color.RGBA{0xc1, 0xf4, 0xcc, 0xff}) {
		return fmt.Errorf("缺少标志的浅绿色圆心")
	}
	return nil
}

func check(web fs.FS) error {
	data, err := fs.ReadFile(web, "manifest.webmanifest")
	if err != nil {
		return err
	}
	if err := checkManifest(data); err != nil {
		return fmt.Errorf("manifest.webmanifest: %w", err)
	}
	// Apple 图标由 HTML 单独引用。只读取约定路径，不跟随清单中的任意 URL。
	apple := icon{"/icons/apple-touch-icon.png", "180x180", "image/png", ""}
	for _, item := range append(android, apple) {
		data, err := fs.ReadFile(web, strings.TrimPrefix(item.Src, "/"))
		if err != nil {
			return err
		}
		if err := checkPNG(data, item.Sizes, item.Purpose == "maskable"); err != nil {
			return fmt.Errorf("%s: %w", item.Src, err)
		}
	}
	return nil
}

func main() {
	if err := check(os.DirFS("web")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("随行助手清单通过，id、start_url、scope 均为 /，显示模式 standalone")
	fmt.Println("4 个 PNG 通过尺寸、文件类型、不透明度、底色和裁切检查（Android 192、512、512 maskable，Apple 180）")
}
