package ingestion

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"unicode"
	"unicode/utf8"

	"docmind/internal/documents"
)

// TextParser uses Poppler in a separate, resource-limited process for untrusted PDFs.
// No shell, user-supplied paths, temporary files or external URLs are used.
type TextParser struct{}

func (TextParser) Check() error {
	for _, name := range []string{"pdftotext", "prlimit", "pdftoppm", "tesseract"} {
		if _, err := exec.LookPath(name); err != nil {
			return errors.New("worker requires Poppler, Tesseract and prlimit")
		}
	}
	return nil
}

func (TextParser) Parse(ctx context.Context, mime string, data []byte) ([]Chunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > 10<<20 {
		return nil, ErrLimit
	}
	var text string
	pdf := mime == "application/pdf"
	switch mime {
	case "text/plain", "text/markdown":
		if len(data) > MaxTextBytes {
			return nil, ErrLimit
		}
		text = string(data)
	case documents.DOCX:
		var err error
		text, err = docxText(ctx, data)
		if err != nil {
			return nil, err
		}
	case "application/pdf":
		var err error
		text, err = pdfText(ctx, data)
		if err != nil {
			return nil, err
		}
	default:
		return nil, ErrInvalid
	}
	if !utf8.ValidString(text) {
		return nil, ErrInvalid
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' && !(pdf && r == '\f') {
			return nil, ErrInvalid
		}
	}
	pages := []string{text}
	if pdf {
		pages = strings.Split(text, "\f")
	}
	var chunks []Chunk
	for p, page := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		runes := []rune(strings.TrimSpace(strings.TrimPrefix(page, "\ufeff")))
		for start := 0; start < len(runes); start += ChunkRunes - OverlapRunes {
			end := min(start+ChunkRunes, len(runes))
			part := strings.TrimSpace(string(runes[start:end]))
			if part != "" {
				if len(chunks) >= MaxChunks {
					return nil, ErrLimit
				}
				c := Chunk{Text: part}
				if pdf {
					n := p + 1
					c.Page = &n
				}
				chunks = append(chunks, c)
			}
			if end == len(runes) {
				break
			}
		}
	}
	if len(chunks) == 0 {
		return nil, ErrEmpty
	}
	return chunks, nil
}

type limitedBuffer struct {
	bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		b.exceeded = true
		return 0, ErrLimit
	}
	return b.Buffer.Write(p)
}
