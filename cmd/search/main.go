package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"docmind/internal/config"
	"docmind/internal/identity"
	"docmind/internal/llm"
	"docmind/internal/rag"
	"docmind/internal/storage/postgres"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	question := flag.String("question", "", "search query")
	ids := flag.String("documents", "", "comma-separated document UUIDs")
	k := flag.Int("top-k", 5, "number of fragments (1-20)")
	account := flag.String("account", identity.Owner, "account owning the documents")
	flag.Parse()
	if !identity.ValidName(*account) {
		return errors.New("invalid -account name")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	provider, err := config.Embeddings(os.Getenv, llm.QueryEmbedding)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(identity.WithAccount(context.Background(), *account), 30*time.Second)
	defer cancel()
	db, err := postgres.Open(ctx, cfg.DatabaseURL, cfg.DBTimeout)
	if err != nil {
		return errors.New("search database unavailable")
	}
	defer db.Close()
	if _, err := config.Billing(os.Getenv, db, provider); err != nil {
		return err
	}
	if err := db.SchemaReady(ctx); err != nil {
		return errors.New("search schema not ready; run migrations")
	}
	searcher := rag.NewSearcher(db, provider)
	searcher.Hybrid = cfg.HybridSearch
	matches, err := searcher.Search(ctx, *question, strings.Split(*ids, ","), *k)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Matches []rag.Match `json:"matches"`
	}{matches})
}
