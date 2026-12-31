package service

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// TestKiroAlignmentReplay runs only local matchers and emits IDs, never request text.
func TestKiroAlignmentReplay(t *testing.T) {
	dir := os.Getenv("KIRO_ALIGNMENT_DIR")
	if dir == "" {
		t.Skip("requires private replay corpus")
	}
	var rules []LocalContentRule
	raw, err := os.ReadFile(filepath.Join(dir, "l.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &rules); err != nil {
		t.Fatal(err)
	}
	engine, err := compileLocalRules(rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.Open(filepath.Join(dir, "cases.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := data.Close(); err != nil {
			t.Errorf("close replay input: %v", err)
		}
	}()
	out, err := os.OpenFile(filepath.Join(dir, "oracle.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := out.Close(); err != nil {
			t.Errorf("close replay output: %v", err)
		}
	}()
	enc, dec := json.NewEncoder(out), json.NewDecoder(data)
	for i := 0; ; i++ {
		var input struct{ Body json.RawMessage }
		if err := dec.Decode(&input); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		res := engine.evaluateInput(ContentModerationProtocolAnthropicMessages, input.Body, ContentModerationProtectionConfig{Enabled: true, DecodeBase64: true, MaxEncodedBytes: 262144})
		ids := map[string]bool{}
		for _, hit := range res.Hits {
			if !hit.Exempted {
				ids[hit.RuleID] = true
			}
		}
		keys := []string{}
		for id := range ids {
			keys = append(keys, id)
		}
		sort.Strings(keys)
		if err := enc.Encode(map[string]any{"hits": keys, "limited": res.ScanLimited, "error": res.Error != "", "blocked": res.Blocked}); err != nil {
			t.Fatal(err)
		}
	}
}
