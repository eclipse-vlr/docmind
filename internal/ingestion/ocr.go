package ingestion

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const maxScans = 20

func runPageTool(ctx context.Context, input []byte, limit int, args ...string) ([]byte, error) {
	options := []string{"--as=805306368", "--cpu=20", "--fsize=0", "--nofile=48", "--"}
	cmd := exec.CommandContext(ctx, "prlimit", append(options, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "OMP_THREAD_LIMIT=1", "LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(input)
	out := &limitedBuffer{limit: limit}
	cmd.Stdout = out
	cmd.Stderr = &limitedBuffer{limit: 4096}
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if out.exceeded {
		return nil, ErrLimit
	}
	if err != nil {
		return nil, ErrInvalid
	}
	return out.Bytes(), nil
}

// Poppler terminates each page with a form feed, including blank pages.
// Keep each OCR result in its original slot, even when it is also blank.
func pdfText(ctx context.Context, data []byte) (string, error) {
	raw, err := runPageTool(ctx, data, MaxTextBytes, "pdftotext", "-enc", "UTF-8", "-eol", "unix", "-", "-")
	if err != nil {
		return "", err
	}
	if bytes.Count(raw, []byte{'\f'}) > MaxChunks {
		return "", ErrLimit
	}
	pages := strings.Split(strings.TrimSuffix(string(raw), "\f"), "\f")
	size, scans := len(raw), 0
	for _, page := range pages {
		if strings.TrimSpace(page) == "" {
			scans++
		}
	}
	if scans > maxScans {
		return "", ErrLimit
	}
	for i, page := range pages {
		if strings.TrimSpace(page) != "" {
			continue
		}
		n := strconv.Itoa(i + 1)
		ppm, err := runPageTool(ctx, data, 8<<20, "pdftoppm", "-f", n, "-l", n, "-scale-to", "2400", "-singlefile", "-gray", "-")
		if err != nil {
			return "", err
		}
		text, err := runPageTool(ctx, ppm, MaxTextBytes-size, "tesseract", "stdin", "stdout", "-l", "rus+eng", "--psm", "6")
		if err != nil {
			return "", err
		}
		if bytes.ContainsRune(text, '\f') {
			return "", ErrInvalid
		}
		pages[i] = string(text)
		size += len(text)
	}
	return strings.Join(pages, "\f"), nil
}
