package anthropictokenizer

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

func minimalPNG(width, height uint32) []byte {
	buf := make([]byte, 24)
	copy(buf[0:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	copy(buf[8:16], []byte{0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R'})
	binary.BigEndian.PutUint32(buf[16:20], width)
	binary.BigEndian.PutUint32(buf[20:24], height)
	return buf
}

func TestCountTokensK1_TextTiers(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int64
	}{
		{"empty", "", 0},
		{"single ascii word", "hello", 1},
		{"two ascii words", "hello world", 4},
		{"cjk sentence", "你好世界", 6},
		{"tier boundary just below 100", strings.Repeat("a", 399), 149},
		{"tier boundary at 100", strings.Repeat("a", 400), 130},
		{"tier boundary just below 200", strings.Repeat("a", 796), 258},
		{"tier boundary at 200", strings.Repeat("a", 800), 250},
		{"tier boundary just below 300", strings.Repeat("a", 1196), 373},
		{"tier boundary at 300", strings.Repeat("a", 1200), 360},
		{"tier boundary just below 800", strings.Repeat("a", 3196), 958},
		{"tier boundary at 800", strings.Repeat("a", 3200), 800},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := countTokensK1(c.text); got != c.want {
				t.Errorf("countTokensK1(%q) = %d, want %d", c.name, got, c.want)
			}
		})
	}
}

func TestK1CountAllTokens_EmptySystemAndMessages(t *testing.T) {
	got := K1CountAllTokens(nil, nil, nil)
	if got != 1 {
		t.Errorf("K1CountAllTokens(nil,nil,nil) = %d, want 1 (floor)", got)
	}
}

func TestK1CountAllTokens_StringSystem(t *testing.T) {
	got := K1CountAllTokens("hello world", nil, nil)
	want := countTokensK1("hello world")
	if got != want {
		t.Errorf("K1CountAllTokens with string system = %d, want %d", got, want)
	}
}

func TestK1CountAllTokens_BlockSystem(t *testing.T) {
	sys := []K1SystemMessage{{Text: "alpha"}, {Text: "beta gamma"}}
	got := K1CountAllTokens(sys, nil, nil)
	want := countTokensK1("alpha") + countTokensK1("beta gamma")
	if got != want {
		t.Errorf("K1CountAllTokens with block system = %d, want %d", got, want)
	}
}

func TestK1CountAllTokens_PlainStringMessageContent(t *testing.T) {
	messages := []any{"hello", "你好"}
	got := K1CountAllTokens(nil, messages, nil)
	want := countTokensK1("hello") + countTokensK1("你好")
	if got != want {
		t.Errorf("plain string message content: got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_TextBlock(t *testing.T) {
	messages := []any{
		[]any{
			map[string]any{"type": "text", "text": "hello world"},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	want := countTokensK1("hello world")
	if got != want {
		t.Errorf("text block: got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_ToolUseBlock(t *testing.T) {
	messages := []any{
		[]any{
			map[string]any{
				"type":  "tool_use",
				"name":  "get_weather",
				"id":    "toolu_01abc",
				"input": map[string]any{"location": "Paris", "unit": "celsius"},
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	schemaJSON, err := marshalK1(map[string]any{"location": "Paris", "unit": "celsius"})
	if err != nil {
		t.Fatalf("marshalK1: %v", err)
	}
	want := countTokensK1("get_weather") + countTokensK1("toolu_01abc") + countTokensK1(string(schemaJSON))
	if got != want {
		t.Errorf("tool_use block: got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_ToolResultBlock(t *testing.T) {
	messages := []any{
		[]any{
			map[string]any{
				"type":        "tool_result",
				"content":     "sunny, 22C",
				"tool_use_id": "toolu_01abc",
				"is_error":    true,
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	want := countTokensK1("sunny, 22C") + countTokensK1("toolu_01abc") + countTokensK1("error")
	if got != want {
		t.Errorf("tool_result block: got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_ToolResultBlockNoError(t *testing.T) {
	messages := []any{
		[]any{
			map[string]any{
				"type":        "tool_result",
				"content":     "sunny, 22C",
				"tool_use_id": "toolu_01abc",
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	want := countTokensK1("sunny, 22C") + countTokensK1("toolu_01abc")
	if got != want {
		t.Errorf("tool_result block (no error): got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_ToolResultNestedBlocks(t *testing.T) {
	messages := []any{
		[]any{
			map[string]any{
				"type": "tool_result",
				"content": []any{
					map[string]any{"type": "text", "text": "line one"},
					map[string]any{"type": "text", "text": "line two"},
				},
				"tool_use_id": "toolu_02",
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	want := countTokensK1("line one") + countTokensK1("line two") + countTokensK1("toolu_02")
	if got != want {
		t.Errorf("tool_result nested blocks: got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_ThinkingBlock(t *testing.T) {
	for _, blockType := range []string{"thinking", "redacted_thinking"} {
		t.Run(blockType, func(t *testing.T) {
			messages := []any{
				[]any{
					map[string]any{"type": blockType, "thinking": "reasoning about the weather"},
				},
			}
			got := K1CountAllTokens(nil, messages, nil)
			want := countTokensK1("reasoning about the weather")
			if got != want {
				t.Errorf("%s block: got %d want %d", blockType, got, want)
			}
		})
	}
}

func TestK1CountAllTokens_ImageBase64PNG(t *testing.T) {
	png := minimalPNG(100, 100)
	data := base64.StdEncoding.EncodeToString(png)
	messages := []any{
		[]any{
			map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": "image/png",
					"data":       data,
				},
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	if got != 85 {
		t.Errorf("100x100 PNG image tokens = %d, want 85 (MIN_IMAGE_TOKENS floor)", got)
	}
}

func TestK1CountAllTokens_ImageBase64PNG_MidSize(t *testing.T) {
	png := minimalPNG(1000, 1000)
	data := base64.StdEncoding.EncodeToString(png)
	messages := []any{
		[]any{
			map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": "image/png",
					"data":       data,
				},
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	if got != 1334 {
		t.Errorf("1000x1000 PNG image tokens = %d, want 1334", got)
	}
}

func TestK1CountAllTokens_ImageBase64PNG_OverCap(t *testing.T) {
	png := minimalPNG(2000, 2000)
	data := base64.StdEncoding.EncodeToString(png)
	messages := []any{
		[]any{
			map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": "image/png",
					"data":       data,
				},
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	if got != 1534 {
		t.Errorf("2000x2000 PNG image tokens = %d, want 1534", got)
	}
}

func TestK1CountAllTokens_ImageUnparseableFallsBackToDefault(t *testing.T) {
	data := base64.StdEncoding.EncodeToString([]byte("not an image"))
	messages := []any{
		[]any{
			map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": "image/png",
					"data":       data,
				},
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	if got != k1DefaultImageTokens {
		t.Errorf("unparseable image tokens = %d, want %d (DEFAULT_IMAGE_TOKENS)", got, k1DefaultImageTokens)
	}
}

func TestK1CountAllTokens_DocumentTextSource(t *testing.T) {
	messages := []any{
		[]any{
			map[string]any{
				"type": "document",
				"source": map[string]any{
					"type":       "text",
					"media_type": "text/plain",
					"data":       "the quick brown fox",
				},
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	want := countTokensK1("the quick brown fox") + countTokensK1("text/plain")
	if got != want {
		t.Errorf("document text source: got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_DocumentURLSource(t *testing.T) {
	messages := []any{
		[]any{
			map[string]any{
				"type": "document",
				"source": map[string]any{
					"type": "url",
					"url":  "https://example.com/doc.pdf",
				},
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	want := countTokensK1("https://example.com/doc.pdf")
	if got != want {
		t.Errorf("document url source: got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_Tools(t *testing.T) {
	tools := []K1Tool{
		{
			Name:        "get_weather",
			Description: "Get the current weather for a location",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"location": map[string]any{"type": "string"}},
				"required":   []any{"location"},
			},
		},
		{
			Name:        "search_web",
			Description: "Search the web for a query",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"query": map[string]any{"type": "string"}},
			},
		},
	}
	got := K1CountAllTokens(nil, nil, tools)

	var want int64
	for _, tool := range tools {
		want += countTokensK1(tool.Name)
		want += countTokensK1(tool.Description)
		schemaJSON, err := marshalK1(tool.InputSchema)
		if err != nil {
			t.Fatalf("marshalK1: %v", err)
		}
		want += countTokensK1(string(schemaJSON))
	}
	if want < 1 {
		want = 1
	}
	if got != want {
		t.Errorf("tools schema counting: got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_MixedCJKAndEnglishConversation(t *testing.T) {
	system := "You are a helpful assistant. 你是一个有用的助手。"
	messages := []any{
		[]any{
			map[string]any{"type": "text", "text": "What's the weather in 北京 today?"},
		},
		[]any{
			map[string]any{
				"type":  "tool_use",
				"name":  "get_weather",
				"id":    "toolu_01xyz",
				"input": map[string]any{"city": "北京"},
			},
		},
		[]any{
			map[string]any{
				"type":        "tool_result",
				"content":     "晴天，22°C",
				"tool_use_id": "toolu_01xyz",
			},
		},
	}

	got := K1CountAllTokens(system, messages, nil)

	want := countTokensK1(system)
	want += countTokensK1("What's the weather in 北京 today?")
	want += countTokensK1("get_weather") + countTokensK1("toolu_01xyz")
	schemaJSON, err := marshalK1(map[string]any{"city": "北京"})
	if err != nil {
		t.Fatalf("marshalK1: %v", err)
	}
	want += countTokensK1(string(schemaJSON))
	want += countTokensK1("晴天，22°C") + countTokensK1("toolu_01xyz")

	if got != want {
		t.Errorf("mixed CJK/English conversation: got %d want %d", got, want)
	}
}

func TestK1CountAllTokens_JSONValueScalars(t *testing.T) {
	messages := []any{
		[]any{
			map[string]any{
				"type": "tool_use",
				"name": "configure",
				"id":   "toolu_03",
				"input": map[string]any{
					"enabled":  true,
					"disabled": false,
					"count":    42.0,
					"ratio":    0.5,
					"note":     nil,
				},
			},
		},
	}
	got := K1CountAllTokens(nil, messages, nil)
	want := countTokensK1("configure") + countTokensK1("toolu_03")
	schemaJSON, err := marshalK1(map[string]any{
		"enabled": true, "disabled": false, "count": 42.0, "ratio": 0.5, "note": nil,
	})
	if err != nil {
		t.Fatalf("marshalK1: %v", err)
	}
	want += countTokensK1(string(schemaJSON))
	if got != want {
		t.Errorf("json value scalars: got %d want %d", got, want)
	}
}

// Expected serializations were produced by serde_json 1.0.148 from the k1 lockfile.
func TestMarshalK1MatchesSerdeJSON(t *testing.T) {
	cases := []struct{ input, want string }{
		{"0.00009999999999999999", "0.0001"},
		{"123456789012345678901234567890.0", "1.2345678901234568e+29"},
		{"1358525270553.50e219", "1.3585252705535e+231"},
		{"25.640e-90", "2.564e-89"},
		{"5e-324", "5e-324"},
		{"42", "42"},
		{"42.0", "42.0"},
		{"1e0", "1.0"},
		{"-0", "-0.0"},
		{"-0.0", "-0.0"},
		{"1000000.0", "1000000.0"},
		{"1e15", "1000000000000000.0"},
		{"1e16", "1e+16"},
		{"1e-5", "0.00001"},
		{"1e-6", "1e-6"},
		{"1e-7", "1e-7"},
		{"1e20", "1e+20"},
		{"1e30", "1e+30"},
		{"9007199254740993", "9007199254740993"},
		{"18446744073709551615", "18446744073709551615"},
		{"18446744073709551616", "1.8446744073709552e+19"},
		{"-9223372036854775809", "-9.223372036854776e+18"},
		{"1.2345678901234567", "1.2345678901234567"},
		{"{\"x\":\"a\\u2028\\u2029<>&\"}", "{\"x\":\"a  <>&\"}"},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			decoder := json.NewDecoder(strings.NewReader(tc.input))
			decoder.UseNumber()
			var v any
			if err := decoder.Decode(&v); err != nil {
				t.Fatal(err)
			}
			got, err := marshalK1(v)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMarshalK1PreservesLiteralUnicodeEscapes(t *testing.T) {
	v := map[string]any{"x": `\u2028` + "\u2028" + `\u2029` + "\u2029"}
	got, err := marshalK1(v)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"x\":\"\\\\u2028\u2028\\\\u2029\u2029\"}"
	if string(got) != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestK1EstimatorMalformedSourceAndNull(t *testing.T) {
	cases := []struct {
		value any
		want  int64
	}{
		{nil, 1},
		{[]any{map[string]any{"type": "document", "source": nil}}, 1},
		{[]any{map[string]any{"type": "image", "source": "abcd"}}, 1},
		{[]any{map[string]any{"type": "document", "source": []any{true, nil}}}, 2},
	}
	for _, tc := range cases {
		if got := countMessageContentTokensK1(tc.value); got != tc.want {
			t.Fatalf("%v: got %d want %d", tc.value, got, tc.want)
		}
	}
}

func TestK1EstimatorWebPSourceLengthAndBase64Padding(t *testing.T) {
	data := make([]byte, 30)
	copy(data, "RIFF")
	copy(data[8:], "WEBPVP8L")
	if got := estimateImageTokensFromBytesK1(data); got != 85 {
		t.Fatalf("30-byte VP8L: got %d want 85", got)
	}
	if got := estimateImageTokensFromBytesK1(data[:25]); got != 1600 {
		t.Fatalf("short VP8L: got %d want 1600", got)
	}
	png := minimalPNG(100, 100)
	png = append(png, 0)
	valid := base64.StdEncoding.EncodeToString(png)
	// Rust STANDARD rejects nonzero trailing bits even when decoded bytes would match.
	invalid := valid[:len(valid)-3] + "B=="
	if got := estimateImageTokensFromBase64K1(invalid); got != 1600 {
		t.Fatalf("noncanonical padding: got %d want 1600", got)
	}
}
