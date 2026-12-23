package pdf

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// RecognizePage renders only the requested page and keeps its original page number.
func RecognizePage(ctx context.Context, path string, page int) (string, error) {
	pageNumber := strconv.Itoa(page)
	image, err := exec.CommandContext(ctx, "pdftoppm", "-png", "-gray", "-scale-to", "2400",
		"-f", pageNumber, "-l", pageNumber, "-singlefile", path).Output()
	if err != nil {
		return "", fmt.Errorf("渲染 PDF 第 %d 页: %w", page, err)
	}
	ocr := exec.CommandContext(ctx, "tesseract", "stdin", "stdout", "-l", "chi_sim+eng", "--psm", "3")
	ocr.Stdin = bytes.NewReader(image)
	ocr.Env = append(ocr.Environ(), "OMP_THREAD_LIMIT=1")
	text, err := ocr.Output()
	if err != nil {
		return "", fmt.Errorf("识别扫描页第 %d 页: %w", page, err)
	}
	return strings.TrimSpace(string(text)), nil
}
