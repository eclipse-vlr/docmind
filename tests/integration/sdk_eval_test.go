package integration

import (
	"context"
	"crypto/sha256"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"docmind/internal/ingestion"
	"docmind/internal/llm"
	"docmind/internal/rag"
)

// Read public package documentation from the SDK, never the user's library.
// One passage per document, including near neighbours with similar vocabulary.
var sdkFiles = []string{
	"archive/tar/common.go", "archive/zip/struct.go",
	"compress/gzip/gunzip.go", "compress/flate/inflate.go", "compress/zlib/reader.go", "compress/bzip2/bzip2.go",
	"encoding/base32/base32.go", "encoding/base64/base64.go", "encoding/csv/reader.go", "encoding/hex/hex.go",
	"encoding/json/encode.go", "encoding/xml/xml.go", "image/jpeg/reader.go", "image/png/reader.go",
	"image/gif/reader.go", "text/tabwriter/tabwriter.go", "path/path.go", "path/filepath/path.go",
	"net/http/httptest/httptest.go", "io/fs/fs.go",
}

type sdkCase struct{ question, file, fact string }

var sdkCases = []sdkCase{
	{"Which RFC describes the DEFLATE compressed data format?", "compress/flate/inflate.go", "1951"},
	{"Which RFC is specified for the gzip format?", "compress/gzip/gunzip.go", "1952"},
	{"Какой номер RFC указан для формата zlib?", "compress/zlib/reader.go", "1950"},
	{"Какой номер RFC упомянут для CSV?", "encoding/csv/reader.go", "4180"},
	{"Which standard defines JPEG according to the package documentation?", "image/jpeg/reader.go", "T.81"},
	{"What algorithm is used by tabwriter?", "text/tabwriter/tabwriter.go", "Elastic Tabstops"},
	{"Какой пакет Go подходит для путей с разделителями операционной системы?", "path/filepath/path.go", "filepath"},
	{"Which Go package provides tools to test HTTP handlers?", "net/http/httptest/httptest.go", "httptest"},
	{"What is the default network port of the gzip package?", "", ""},
}

func sdkTexts(t *testing.T) []string {
	t.Helper()
	var texts []string
	for _, path := range sdkFiles {
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(runtime.GOROOT(), "src", path), nil, parser.PackageClauseOnly|parser.ParseComments)
		if err != nil || f.Doc == nil {
			t.Fatalf("missing SDK doc %s: %v", path, err)
		}
		body := []rune(strings.TrimSpace(f.Doc.Text()))
		texts = append(texts, string(body[:min(len(body), 650)]))
	}
	return texts
}

func sdkRank(matches []rag.Match, gold string) int {
	for i, m := range matches {
		if m.DocumentID == gold {
			return i + 1
		}
	}
	return 0
}

func hasSDKFact(answer, fact string) bool {
	return fact != "" && regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(fact)+`\b`).MatchString(answer)
}

func checkSDKLabels(t *testing.T, texts []string) {
	t.Helper()
	for _, tc := range sdkCases {
		if tc.file == "" {
			continue
		}
		found := false
		for i, s := range texts {
			if tc.file == sdkFiles[i] && hasSDKFact(s, tc.fact) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing evidence: %s %s", tc.file, tc.fact)
		}
	}
}

func TestSDKLabels(t *testing.T) {
	if hasSDKFact("11951", "1951") || hasSDKFact("T-81", "T.81") || !hasSDKFact("RFC 1951.", "1951") {
		t.Fatal("fact boundary")
	}
	matches := []rag.Match{{DocumentID: "wrong"}, {DocumentID: "gold"}}
	if sdkRank(matches, "gold") != 2 || sdkRank(matches, "missing") != 0 || sdkRank(matches, "wrong") != 1 {
		t.Fatal("rank scoring")
	}
	if runtime.Version() == "go1.27.3" {
		checkSDKLabels(t, sdkTexts(t))
	}
}

type sdkHits []rag.Match

func (h sdkHits) Search(context.Context, string, []string, int) ([]rag.Match, error) { return h, nil }

// TestSDKRetrieval compares both SQL modes with exactly the same embeddings.
// Answer generation uses the vector baseline once per case.
func TestSDKRetrieval(t *testing.T) {
	mode := os.Getenv("DOCMIND_SDK_EVAL")
	if mode == "" {
		t.Skip("opt in with DOCMIND_SDK_EVAL=fake or local")
	}
	if mode != "fake" && mode != "local" {
		t.Fatal("use fake or local")
	}
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("isolated TEST_DATABASE_URL required")
	}
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	defer cancel()
	var embed llm.EmbeddingProvider = llm.Fake{}
	var chat llm.ChatProvider = llm.FakeChat{}
	var err error
	if mode == "local" {
		base := os.Getenv("OLLAMA_URL")
		embed, err = llm.NewOllamaEmbeddings(base, "qwen3-embedding:0.6b", "", 120*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		chat, err = llm.NewOllamaChat(base, "qwen3:1.7b", 120*time.Second)
		if err != nil {
			t.Fatal(err)
		}
	}
	texts := sdkTexts(t)
	checkSDKLabels(t, texts)
	ids := make([]string, len(texts))
	gold := map[string]string{}
	inputs := append([]string{}, texts...)
	for _, tc := range sdkCases {
		inputs = append(inputs, tc.question)
	}
	t.Logf("go=%s inputs=%x model=%s", runtime.Version(), sha256.Sum256([]byte(strings.Join(inputs, "\x00"))), embed.Model())
	vectors, err := embed.Embed(ctx, inputs)
	if err != nil {
		t.Fatal(err)
	}
	for i, text := range texts {
		d := queuedDocument(t, f, text)
		ids[i] = d.ID
		gold[sdkFiles[i]] = d.ID
		job := claim(t, f)
		if job.DocumentID != d.ID {
			t.Fatal("unexpected claim")
		}
		job.Model = embed.Model()
		if err := f.repo.CompleteJob(ctx, job, []ingestion.Chunk{{Text: text, Embedding: vectors[i]}}); err != nil {
			t.Fatal(err)
		}
	}
	hits := make([]sdkHits, len(sdkCases))
	for i, tc := range sdkCases {
		for _, hybrid := range []bool{false, true} {
			lexical := ""
			if hybrid {
				lexical = tc.question
			}
			matches, err := f.repo.SearchChunks(ctx, ids, embed.Model(), vectors[len(ids)+i], 5, lexical)
			if err != nil || len(matches) != 5 {
				t.Fatalf("case %d: %d hits, err %v", i, len(matches), err)
			}
			if !hybrid {
				hits[i] = matches
			}
			if tc.file != "" {
				t.Logf("case=%d hybrid=%t rank=%d", i, hybrid, sdkRank(matches, gold[tc.file]))
			}
		}
	}
	for i, tc := range sdkCases {
		answer, err := rag.NewQuestions(hits[i], chat).Ask(ctx, tc.question, ids)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		ok := answer.Answer == rag.InsufficientAnswer && len(answer.Sources) == 0
		if tc.file != "" {
			ok = false
			for _, source := range answer.Sources {
				if source.DocumentID == gold[tc.file] && hasSDKFact(answer.Answer, tc.fact) {
					ok = true
				}
			}
		}
		t.Logf("case=%d reference_check=%t answer=%q", i, ok, answer.Answer)
	}
}
