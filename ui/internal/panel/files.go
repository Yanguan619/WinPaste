package panel

import (
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
)

// splitPaths 把多文件条目的内容拆成路径列表（引擎用换行分隔）。
func splitPaths(content string) []string {
	parts := strings.Split(content, "\n")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// imageExtensions 与引擎侧的 image 判定保持一致（clipboard/mod.rs、pipeline.rs）。
var imageExtensions = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".jfif": true,
	".gif": true, ".bmp": true, ".webp": true, ".svg": true,
}

func imagePaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if isImagePath(p) {
			out = append(out, p)
		}
	}
	return out
}

func isImagePath(path string) bool {
	return imageExtensions[strings.ToLower(filepath.Ext(path))]
}

// fileThumb 直接从磁盘读图片文件，缩到 maxSide 以内。SVG 解不了（非位图），
// 返回 nil 让调用方用占位图。结果按路径缓存，滚动时不会反复解码。
func (p *Panel) fileThumb(path string, maxSide int) *ui.Bitmap {
	key := "file:" + path
	if bmp, ok := p.thumbs[key]; ok {
		return bmp
	}
	if len(p.thumbs) >= 96 {
		p.thumbs = map[any]*ui.Bitmap{}
	}
	if strings.EqualFold(filepath.Ext(path), ".svg") {
		p.thumbs[key] = nil
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		p.thumbs[key] = nil
		return nil
	}
	bmp, err := ui.DecodeBitmapScaled(data, maxSide)
	if err != nil {
		log.Printf("panel: file thumb %s: %v", path, err)
		p.thumbs[key] = nil
		return nil
	}
	p.thumbs[key] = bmp
	return bmp
}
