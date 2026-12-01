// Optional historical capture validation; private request bodies are never committed.
package anthropictokenizer

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestK1CountAllTokensGoldenCapture(t *testing.T) {
	path := os.Getenv("K1_GOLDEN_CAPTURE_INPUT")
	if path == "" {
		t.Skip("set K1_GOLDEN_CAPTURE_INPUT to the k1cap-bodies JSONL path to run this golden test")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = file.Close() }()

	type billing struct {
		RequestInputTokens int `json:"requestInputTokens"`
	}
	type record struct {
		ID              string          `json:"id"`
		Body            json.RawMessage `json:"body"`
		ExternalBilling *billing        `json:"external_billing"`
	}

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)

	checked := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var r record
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("decode record: %v", err)
		}
		if r.ExternalBilling == nil || r.ExternalBilling.RequestInputTokens <= 0 {
			continue
		}
		var payload map[string]any
		decoder := json.NewDecoder(bytes.NewReader(r.Body))
		decoder.UseNumber()
		if err := decoder.Decode(&payload); err != nil {
			t.Fatalf("record %s: decode body: %v", r.ID, err)
		}
		got := int(K1CountAllTokens(
			k1estimatorTestSystem(payload["system"]),
			k1estimatorTestMessages(payload["messages"]),
			k1estimatorTestTools(payload["tools"]),
		))
		checked++
		if got != r.ExternalBilling.RequestInputTokens {
			t.Errorf("record %s: K1CountAllTokens = %d, want %d (external_billing.requestInputTokens)",
				r.ID, got, r.ExternalBilling.RequestInputTokens)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}
	if checked == 0 {
		t.Fatalf("no records with external_billing.requestInputTokens found in %s", path)
	}
	t.Logf("checked %d captured records against K1CountAllTokens", checked)
}

func k1estimatorTestSystem(value any) any {
	switch v := value.(type) {
	case string:
		return v
	case []any:
		blocks := make([]K1SystemMessage, 0, len(v))
		for _, item := range v {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			text, _ := block["text"].(string)
			blocks = append(blocks, K1SystemMessage{Text: text})
		}
		return blocks
	default:
		return nil
	}
}

func k1estimatorTestMessages(value any) []any {
	messages, ok := value.([]any)
	if !ok {
		return nil
	}
	contents := make([]any, 0, len(messages))
	for _, item := range messages {
		msg, ok := item.(map[string]any)
		if !ok {
			contents = append(contents, nil)
			continue
		}
		contents = append(contents, msg["content"])
	}
	return contents
}

func k1estimatorTestTools(value any) []K1Tool {
	tools, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]K1Tool, 0, len(tools))
	for _, item := range tools {
		tool, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := tool["name"].(string)
		description, _ := tool["description"].(string)
		out = append(out, K1Tool{
			Name:        name,
			Description: description,
			InputSchema: tool["input_schema"],
		})
	}
	return out
}
