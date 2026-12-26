package documents

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

const DOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

// DOCXPart selects only the main XML stream. Never unpack archive paths.
func DOCXPart(data []byte) (*zip.File, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 4096 {
		return nil, ErrUnsupported
	}
	var main *zip.File
	types := false
	for _, f := range z.File {
		switch f.Name {
		case "[Content_Types].xml":
			if types || !validManifest(f) {
				return nil, ErrUnsupported
			}
			types = true
		case "word/document.xml":
			if main != nil || f.Flags&1 != 0 || f.UncompressedSize64 > 16<<20 || f.UncompressedSize64 == 0 {
				return nil, ErrUnsupported
			}
			main = f
		}
		if strings.HasSuffix(strings.ToLower(f.Name), "vbaproject.bin") {
			return nil, ErrUnsupported
		}
	}
	if main == nil || !types {
		return nil, ErrUnsupported
	}
	return main, nil
}

func validManifest(f *zip.File) bool {
	const ns = "http://schemas.openxmlformats.org/package/2006/content-types"
	const limit = 512 << 10
	if f.Flags&1 != 0 || f.UncompressedSize64 > limit {
		return false
	}
	r, err := f.Open()
	if err != nil {
		return false
	}
	defer r.Close()
	d := xml.NewDecoder(io.LimitReader(r, limit+1))
	depth := 0
	root, found := false, false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return found && depth == 0
		}
		if err != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.Directive:
			return false
		case xml.CharData:
			if !root {
				t = bytes.TrimPrefix(t, []byte("\uFEFF"))
			}
			if len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		case xml.EndElement:
			depth--
		case xml.StartElement:
			depth++
			if depth == 1 {
				if root || t.Name != (xml.Name{Space: ns, Local: "Types"}) {
					return false
				}
				root = true
				continue
			}
			if depth != 2 || t.Name.Space != ns {
				return false
			}
			if t.Name.Local == "Default" {
				continue
			}
			if t.Name.Local != "Override" {
				return false
			}
			var path, mime string
			for _, a := range t.Attr {
				if a.Name.Space != "" {
					continue
				}
				switch a.Name.Local {
				case "PartName":
					path = a.Value
				case "ContentType":
					mime = a.Value
				}
			}
			if path == "/word/document.xml" {
				if found || mime != DOCX+".main+xml" {
					return false
				}
				found = true
			}
		}
	}
}
