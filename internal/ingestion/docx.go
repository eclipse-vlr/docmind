package ingestion

import (
	"context"
	"encoding/xml"
	"io"
	"strings"

	"docmind/internal/documents"
)

func docxText(ctx context.Context, data []byte) (string, error) {
	part, err := documents.DOCXPart(data)
	if err != nil {
		return "", ErrInvalid
	}
	reader, err := part.Open()
	if err != nil {
		return "", ErrInvalid
	}
	defer reader.Close()
	decoder := xml.NewDecoder(io.LimitReader(reader, 16<<20+1))
	var out strings.Builder
	var ns string
	depth := 0
	body, seenBody, inText := false, false, false
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", ErrInvalid
		}
		switch t := tok.(type) {
		case xml.Directive:
			return "", ErrInvalid
		case xml.StartElement:
			depth++
			if depth > 128 {
				return "", ErrLimit
			}
			if depth == 1 {
				if ns != "" {
					return "", ErrInvalid
				}
				ns = t.Name.Space
				if t.Name.Local != "document" || (ns != "http://schemas.openxmlformats.org/wordprocessingml/2006/main" && ns != "http://purl.oclc.org/ooxml/wordprocessingml/main") {
					return "", ErrInvalid
				}
			}
			if t.Name.Space != ns {
				continue
			}
			if depth == 2 && t.Name.Local == "body" {
				if seenBody {
					return "", ErrInvalid
				}
				body, seenBody = true, true
			}
			if !body {
				continue
			}
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				out.WriteByte('\t')
			case "br", "cr":
				out.WriteByte('\n')
			}
		case xml.EndElement:
			if t.Name.Space == ns && body {
				switch t.Name.Local {
				case "t":
					inText = false
				case "p":
					out.WriteByte('\n')
				case "body":
					body = false
				}
			}
			depth--
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(strings.TrimPrefix(string(t), "\uFEFF")) != "" {
				return "", ErrInvalid
			}
			if inText && body {
				out.Write(t)
			}
		}
		if out.Len() > MaxTextBytes {
			return "", ErrLimit
		}
	}
	if !seenBody || depth != 0 {
		return "", ErrInvalid
	}
	return out.String(), nil
}
