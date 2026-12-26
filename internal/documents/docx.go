package documents

import (
	"archive/zip"
	"bytes"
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
