package rag

import "time"

type HistoryEntry struct {
	ID        int64             `json:"id,string"`
	CreatedAt time.Time         `json:"created_at"`
	Question  string            `json:"question"`
	Documents map[string]string `json:"documents"`
	Result    Answer            `json:"result"`
}
