package qwenguardtokenizer

import (
	"context"
	_ "embed"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

//go:embed golden.json
var goldenJSON []byte

func TestPinnedHuggingFaceReference(t *testing.T) {
	var cases []struct {
		Text   string `json:"text"`
		IDs    []int  `json:"ids"`
		Prompt int    `json:"prompt_tokens"`
	}
	if err := json.Unmarshal(goldenJSON, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		ids, err := Encode(context.Background(), c.Text)
		if err != nil {
			t.Fatal(i, err)
		}
		if !reflect.DeepEqual(ids, c.IDs) {
			t.Fatalf("case %d token IDs differ: got %d expected %d", i, len(ids), len(c.IDs))
		}
		n, err := PromptTokens(context.Background(), c.Text)
		if err != nil || n != c.Prompt {
			t.Fatalf("case %d template tokens %d expected %d err=%v", i, n, c.Prompt, err)
		}
	}
}

func TestChunksPreserveInputAndOverlap(t *testing.T) {
	for _, text := range []string{strings.Repeat("中文测试abc😀 ", 1800), strings.Repeat("αβγ漢字\u0301", 2800), strings.Repeat("a", 24001)} {
		chunks, err := Split(context.Background(), text, 1000, MaxChunks, 64)
		if err != nil {
			t.Fatal(err)
		}
		end := 0
		for i, chunk := range chunks {
			n, err := PromptTokens(context.Background(), chunk)
			if err != nil || n > 1000 {
				t.Fatal(n, err)
			}
			if i == 0 {
				if !strings.HasPrefix(text, chunk) {
					t.Fatal("prefix lost")
				}
				end = len(chunk)
				continue
			}
			// Find the next overlapping occurrence at or before the prior end.
			found := -1
			prior := []rune(text[:end])
			overlapBytes := len(string(prior[max(0, len(prior)-64):]))
			for j := max(0, end-overlapBytes); j <= end && j+len(chunk) <= len(text); j++ {
				if text[j:j+len(chunk)] == chunk && j+len(chunk) > end {
					found = j
					break
				}
			}
			if found < 0 {
				t.Fatal("gap or no progress")
			}
			end = found + len(chunk)
		}
		if end != len(text) {
			t.Fatal("input suffix not covered", end, len(text))
		}
	}
}

func TestChunkLimitsAndCancellation(t *testing.T) {
	_, err := Split(context.Background(), strings.Repeat("安全测试。", 4000), 512, 1, 64)
	if err != ErrChunkLimit {
		t.Fatal("expected explicit incomplete error", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Split(ctx, "hello", 6000, 32, 128); err == nil {
		t.Fatal("cancelled tokenization completed")
	}
}
