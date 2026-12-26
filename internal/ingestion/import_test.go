package ingestion

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"docmind/internal/documents"
)

func TestMixedScan(t *testing.T) {
	data, err := os.ReadFile("testdata/mixed.pdf")
	if err != nil {
		t.Fatal(err)
	}
	chunks, err := (TextParser{}).Parse(context.Background(), "application/pdf", data)
	if err != nil || len(chunks) != 2 {
		t.Fatal(chunks, err)
	}
	for i, want := range []string{"Agenda", "Регистрация в 09:30"} {
		if chunks[i].Text != want || chunks[i].Page == nil || *chunks[i].Page != i+1 {
			t.Fatalf("page %d: %q", i+1, chunks[i].Text)
		}
	}
}

func TestScanLimit(t *testing.T) {
	data := testPDF(make([]string, maxScans+1)...)
	if _, err := (TextParser{}).Parse(context.Background(), "application/pdf", data); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

func TestWordImport(t *testing.T) {
	manifest := `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/document.xml" ContentType="` + documents.DOCX + `.main+xml"/></Types>`
	wrap := func(content string, extra ...string) []byte {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for _, name := range append([]string{"[Content_Types].xml", "word/document.xml"}, extra...) {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			part := content
			if name == "[Content_Types].xml" {
				part = manifest
			}
			if _, err = w.Write([]byte(part)); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	const start = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`
	const end = "</w:body></w:document>"
	const body = `<w:p><w:r><w:t>Дата</w:t><w:tab/><w:t>встречи</w:t></w:r></w:p><w:tbl><w:tr><w:tc><w:p><w:r><w:t>Май &amp; июнь</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`
	data := wrap("\uFEFF" + start + body + end)
	_, mime, err := documents.ValidateUpload("report.DOCX", data)
	if err != nil || mime != documents.DOCX {
		t.Fatal(err)
	}
	got, err := (TextParser{}).Parse(context.Background(), mime, data)
	if err != nil || len(got) != 1 || got[0].Text != "Дата\tвстречи\nМай & июнь" || got[0].Page != nil {
		t.Fatal(got, err)
	}
	for _, bad := range [][]byte{[]byte("not a zip"), wrap(body, "word/document.xml"), wrap(body, "word/vbaProject.bin"), wrap("<html/>"), wrap(start + body),
		wrap(start + body + end + "extra"), wrap(start+body+end, "[Content_Types].xml"), wrap(strings.TrimSuffix(start, "<w:body>") + "</w:document>" + start + body + end)} {
		if _, err := (TextParser{}).Parse(context.Background(), mime, bad); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	validManifest := manifest
	for _, invalid := range []string{"<Types", strings.Replace(manifest, documents.DOCX, "application/other", 1), manifest + manifest} {
		manifest = invalid
		if _, _, err := documents.ValidateUpload("bad.docx", wrap(start+body+end)); err == nil {
			t.Error("accepted invalid manifest")
		}
	}
	manifest = validManifest
	long := wrap(start + "<w:t>" + strings.Repeat("x", MaxTextBytes+1) + "</w:t>" + end)
	if _, err := (TextParser{}).Parse(context.Background(), mime, long); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}
