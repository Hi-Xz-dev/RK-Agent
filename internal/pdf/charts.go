package pdf

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	ChartCaption = regexp.MustCompile(`(?im)^\s*(?:图\s*\d+|fig(?:ure)?\.?\s+\d+)`)
	chartRange   = regexp.MustCompile(`^[0-9]+[—–−-][0-9]+$`)
)

type chartWord struct {
	image.Rectangle
	text string
}

type chartBlock struct {
	image.Rectangle
	color uint32
}

func ExtractChartPage(ctx context.Context, path string, page int) (string, error) {
	dir, err := os.MkdirTemp("", "rk-chart-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)

	pageNo := strconv.Itoa(page)
	if err := exec.CommandContext(ctx, "pdfimages", "-png", "-f", pageNo, "-l", pageNo,
		path, filepath.Join(dir, "image")).Run(); err != nil {
		return "", err
	}
	images, err := filepath.Glob(filepath.Join(dir, "*.png"))
	if err != nil {
		return "", err
	}
	var charts []string
	for _, name := range images {
		file, err := os.Open(name)
		if err != nil {
			return "", err
		}
		chart, err := png.Decode(file)
		file.Close()
		if err != nil {
			return "", err
		}
		if chart.Bounds().Dx() < 300 || chart.Bounds().Dy() < 150 {
			continue
		}
		values, err := readBarChart(ctx, chart)
		if err != nil {
			return "", err
		}
		if values != "" {
			charts = append(charts, values)
		}
	}
	return strings.Join(charts, "\n\n"), nil
}

func chartOCR(ctx context.Context, img image.Image, mode string, args ...string) ([]byte, error) {
	var input bytes.Buffer
	if err := png.Encode(&input, img); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "tesseract", append([]string{
		"stdin", "stdout", "-l", "chi_sim+eng", "--psm", mode,
	}, args...)...)
	cmd.Stdin = &input
	cmd.Env = append(cmd.Environ(), "OMP_THREAD_LIMIT=1")
	return cmd.Output()
}

func chartWords(data []byte) []chartWord {
	var words []chartWord
	for _, row := range strings.Split(string(data), "\n") {
		fields := strings.SplitN(row, "\t", 12)
		if len(fields) != 12 || fields[0] != "5" || strings.TrimSpace(fields[11]) == "" {
			continue
		}
		x, _ := strconv.Atoi(fields[6])
		y, _ := strconv.Atoi(fields[7])
		w, _ := strconv.Atoi(fields[8])
		h, _ := strconv.Atoi(fields[9])
		words = append(words, chartWord{image.Rect(x, y, x+w, y+h), strings.TrimSpace(fields[11])})
	}
	return words
}

func readBarChart(ctx context.Context, img image.Image) (string, error) {
	blocks := chartBlocks(img)
	bars := commonBaseline(blocks, img.Bounds())
	if len(bars) < 3 {
		return "", nil
	}
	data, err := chartOCR(ctx, img, "11", "tsv")
	if err != nil {
		return "", err
	}
	words := chartWords(data)
	baseline := bars[0].Max.Y
	var categories []chartWord
	for _, word := range words {
		if word.Min.Y >= baseline && word.Min.Y <= baseline+img.Bounds().Dy()/9 && chartRange.MatchString(word.text) {
			labelRight := word.Max.X
			for _, after := range words {
				if after.Min.X >= word.Max.X && after.Min.X < word.Max.X+20 &&
					after.Min.Y >= word.Min.Y-8 && after.Min.Y <= word.Min.Y+8 && after.text == "时" {
					word.text += " 时"
					labelRight = after.Max.X
					break
				}
			}
			word.Max.X = labelRight
			categories = append(categories, word)
		}
	}
	if len(categories) < 2 {
		return "", nil
	}
	legend := chartLegend(blocks, bars, words)
	if len(legend) == 0 {
		return "", nil
	}
	label := "柱状图读取记录（按图例、横轴和柱顶标注）"
	for _, word := range words {
		if word.text == "笔" && word.Min.Y > baseline {
			label += "，单位：笔"
			break
		}
	}

	type cropImage interface {
		SubImage(image.Rectangle) image.Image
	}
	crop, ok := img.(cropImage)
	if !ok {
		return "", nil
	}
	type peak struct {
		number  float64
		value   string
		windows []string
	}
	var values, seriesOrder []string
	peaks := make(map[string]peak)
	seen := make(map[string]bool)
	for _, bar := range bars {
		series := legend[bar.color]
		if series == "" {
			continue
		}
		center := (bar.Min.X + bar.Max.X) / 2
		nearest := categories[0]
		for _, category := range categories[1:] {
			if absInt(center-(category.Min.X+category.Max.X)/2) < absInt(center-(nearest.Min.X+nearest.Max.X)/2) {
				nearest = category
			}
		}
		top := bar.Min.Y
		rect := image.Rect(bar.Min.X-10, top-img.Bounds().Dy()/18, bar.Max.X+10, top-2).Intersect(img.Bounds())
		raw, err := chartOCR(ctx, crop.SubImage(rect), "7", "-c", "tessedit_char_whitelist=0123456789.")
		if err != nil {
			return "", err
		}
		number := strings.TrimSpace(string(raw))
		if !Number.MatchString(number) {
			continue
		}
		key := nearest.text + " | " + series
		if seen[key] {
			return "", nil
		}
		seen[key] = true
		values = append(values, key+"："+number)
		n, err := strconv.ParseFloat(number, 64)
		if err != nil {
			return "", nil
		}
		best, exists := peaks[series]
		if !exists {
			seriesOrder = append(seriesOrder, series)
		}
		switch {
		case !exists || n > best.number:
			peaks[series] = peak{n, number, []string{nearest.text}}
		case n == best.number:
			best.windows = append(best.windows, nearest.text)
			peaks[series] = best
		}
	}
	// 任一柱缺失会影响最大值和比较题。此时保留原图出处而不索引不完整的数据。
	if len(values) != len(bars) || len(values) != len(categories)*len(legend) {
		return "", nil
	}
	var summaries []string
	for _, series := range seriesOrder {
		p := peaks[series]
		summaries = append(summaries, series+"最多的时段："+strings.Join(p.windows, "、")+"；最大值："+p.value)
	}
	return label + "\n" + strings.Join(summaries, "\n") + "\n" + strings.Join(values, "\n"), nil
}

func commonBaseline(blocks []chartBlock, bounds image.Rectangle) []chartBlock {
	var largest []chartBlock
	for _, block := range blocks {
		if block.Dy() < bounds.Dy()/30 {
			continue
		}
		var group []chartBlock
		for _, candidate := range blocks {
			if absInt(block.Max.Y-candidate.Max.Y) <= 2 && candidate.Dy() >= bounds.Dy()/30 {
				group = append(group, candidate)
			}
		}
		if len(group) > len(largest) {
			largest = group
		}
	}
	sort.Slice(largest, func(i, j int) bool { return largest[i].Min.X < largest[j].Min.X })
	return largest
}

func chartLegend(blocks, bars []chartBlock, words []chartWord) map[uint32]string {
	top := bars[0].Min.Y
	for _, bar := range bars[1:] {
		top = min(top, bar.Min.Y)
	}
	legend := make(map[uint32]string)
	for _, bar := range bars {
		if legend[bar.color] != "" {
			continue
		}
		for _, block := range blocks {
			if block.color != bar.color || block.Max.Y >= top || block.Dy() >= bar.Dx() {
				continue
			}
			right := block.Max.X + bar.Dx()*5
			for _, neighbor := range blocks {
				if neighbor.Min.X > block.Max.X && absInt(neighbor.Min.Y-block.Min.Y) <= 4 {
					right = min(right, neighbor.Min.X)
				}
			}
			var text []string
			for _, word := range words {
				if word.Min.X >= block.Max.X && word.Min.X < right &&
					absInt((word.Min.Y+word.Max.Y)/2-(block.Min.Y+block.Max.Y)/2) <= 10 {
					text = append(text, word.text)
				}
			}
			if len(text) > 0 {
				legend[bar.color] = strings.Join(text, "")
				break
			}
		}
	}
	return legend
}

func chartBlocks(img image.Image) []chartBlock {
	bounds := img.Bounds()
	imgWidth, imgHeight := bounds.Dx(), bounds.Dy()
	// 边界过大的图片跳过图表识别，避免为像素连通区域分配过多内存。
	if imgWidth*imgHeight > 5_000_000 {
		return nil
	}
	pixels := make([]uint32, imgWidth*imgHeight)
	for y := 0; y < imgHeight; y++ {
		for x := 0; x < imgWidth; x++ {
			p := color.NRGBAModel.Convert(img.At(x+bounds.Min.X, y+bounds.Min.Y)).(color.NRGBA)
			if p.A == 255 && max(p.R, p.G, p.B)-min(p.R, p.G, p.B) >= 32 {
				pixels[y*imgWidth+x] = (uint32(p.R>>3)<<10 | uint32(p.G>>3)<<5 | uint32(p.B>>3)) + 1
			}
		}
	}
	var blocks []chartBlock
	var pending []int
	for i, key := range pixels {
		if key == 0 {
			continue
		}
		pending = append(pending[:0], i)
		pixels[i] = 0
		minX, minY, maxX, maxY := i%imgWidth, i/imgWidth, i%imgWidth, i/imgWidth
		for j := 0; j < len(pending); j++ {
			pos := pending[j]
			x, y := pos%imgWidth, pos/imgWidth
			minX, minY = min(minX, x), min(minY, y)
			maxX, maxY = max(maxX, x), max(maxY, y)
			for _, candidate := range []image.Point{{X: x - 1, Y: y}, {X: x + 1, Y: y}, {X: x, Y: y - 1}, {X: x, Y: y + 1}} {
				if candidate.X < 0 || candidate.X >= imgWidth || candidate.Y < 0 || candidate.Y >= imgHeight {
					continue
				}
				next := candidate.Y*imgWidth + candidate.X
				if pixels[next] == key {
					pixels[next] = 0
					pending = append(pending, next)
				}
			}
		}
		rect := image.Rect(minX, minY, maxX+1, maxY+1).Add(bounds.Min)
		if rect.Dx() >= 12 && rect.Dy() >= 10 && len(pending) >= rect.Dx()*rect.Dy()*9/10 {
			blocks = append(blocks, chartBlock{rect, key})
		}
	}
	return blocks
}

func absInt(n int) int {
	return max(n, -n)
}
