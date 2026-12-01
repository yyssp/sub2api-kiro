// Kiro.rs 5b5bfaf4 src/token.rs local estimator; cache planning only.
package anthropictokenizer

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const k1DefaultImageTokens = 1_600

const k1MinImageTokens = 85

const (
	k1ImageMaxBilledPixels = 1_150_000
	k1ImagePixelsPerToken  = 750
)

func isNonWesternCharK1(c rune) bool {
	switch {
	case c <= 0x007F:
		return false
	case c >= 0x0080 && c <= 0x00FF:
		return false
	case c >= 0x0100 && c <= 0x024F:
		return false
	case c >= 0x1E00 && c <= 0x1EFF:
		return false
	case c >= 0x2C60 && c <= 0x2C7F:
		return false
	case c >= 0xA720 && c <= 0xA7FF:
		return false
	case c >= 0xAB30 && c <= 0xAB6F:
		return false
	default:
		return true
	}
}

// K1CountTokens applies k1's per-text character weighting and tier multiplier.
func K1CountTokens(text string) int64 {
	return countTokensK1(text)
}

// K1MarshalJSON serializes decoded JSON values with k1's serde_json semantics.
func K1MarshalJSON(value any) ([]byte, error) {
	return marshalK1(value)
}

func countTokensK1(text string) int64 {
	var charUnits float64
	for _, c := range text {
		if isNonWesternCharK1(c) {
			charUnits += 4.0
		} else {
			charUnits += 1.0
		}
	}
	tokens := charUnits / 4.0

	var acc float64
	switch {
	case tokens < 100:
		acc = tokens * 1.5
	case tokens < 200:
		acc = tokens * 1.3
	case tokens < 300:
		acc = tokens * 1.25
	case tokens < 800:
		acc = tokens * 1.2
	default:
		acc = tokens * 1.0
	}
	return int64(acc) // truncates toward zero, matching Rust's `as u64` on a non-negative float
}

// K1SystemMessage carries one Anthropic system block.
type K1SystemMessage struct {
	Text string
}

// K1Tool carries the fields counted by the k1 estimator.
type K1Tool struct {
	Name        string
	Description string
	InputSchema any
}

// K1CountAllTokens sums independently weighted request blocks, matching k1.
func K1CountAllTokens(system any, messages []any, tools []K1Tool) int64 {
	var total int64

	switch sys := system.(type) {
	case nil:
	case string:
		total += countTokensK1(sys)
	case []K1SystemMessage:
		for _, msg := range sys {
			total += countTokensK1(msg.Text)
		}
	}

	for _, content := range messages {
		total += countMessageContentTokensK1(content)
	}

	for _, tool := range tools {
		total += countTokensK1(tool.Name)
		total += countTokensK1(tool.Description)
		schemaJSON, err := marshalK1(tool.InputSchema)
		if err == nil {
			total += countTokensK1(string(schemaJSON))
		}
	}

	if total < 1 {
		return 1
	}
	return total
}

func countMessageContentTokensK1(content any) int64 {
	switch v := content.(type) {
	case string:
		return countTokensK1(v)
	case []any:
		var total int64
		for _, item := range v {
			total += countContentBlockTokensK1(item)
		}
		return total
	default:
		return countJSONValueTokensK1(v)
	}
}

func asStringField(block map[string]any, key string) (string, bool) {
	s, ok := block[key].(string)
	return s, ok
}

func countContentBlockTokensK1(blockValue any) int64 {
	block, ok := blockValue.(map[string]any)
	if !ok {
		return countJSONValueTokensK1(blockValue)
	}
	blockType, _ := block["type"].(string)
	switch blockType {
	case "text":
		if text, ok := asStringField(block, "text"); ok {
			return countTokensK1(text)
		}
		return 0
	case "tool_result":
		var total int64
		if content, ok := block["content"]; ok {
			total += countToolResultContentTokensK1(content)
		}
		if toolUseID, ok := asStringField(block, "tool_use_id"); ok {
			total += countTokensK1(toolUseID)
		}
		if isError, ok := block["is_error"].(bool); ok && isError {
			total += countTokensK1("error")
		}
		return total
	case "tool_use":
		var total int64
		if name, ok := asStringField(block, "name"); ok {
			total += countTokensK1(name)
		}
		if id, ok := asStringField(block, "id"); ok {
			total += countTokensK1(id)
		}
		if input, ok := block["input"]; ok {
			total += countJSONValueTokensK1(input)
		}
		return total
	case "document":
		return countDocumentBlockTokensK1(block)
	case "image":
		return countImageBlockTokensK1(block)
	case "thinking", "redacted_thinking":
		if thinking, ok := asStringField(block, "thinking"); ok {
			return countTokensK1(thinking)
		}
		return 0
	default:
		return countJSONValueTokensK1(blockValue)
	}
}

func countToolResultContentTokensK1(content any) int64 {
	switch v := content.(type) {
	case string:
		return countTokensK1(v)
	case []any:
		var total int64
		for _, item := range v {
			total += countContentBlockTokensK1(item)
		}
		return total
	default:
		return countJSONValueTokensK1(v)
	}
}

func countDocumentBlockTokensK1(block map[string]any) int64 {
	sourceValue, exists := block["source"]
	if !exists {
		return countJSONValueTokensK1(block)
	}
	source, ok := sourceValue.(map[string]any)
	if !ok {
		return countJSONValueTokensK1(sourceValue)
	}
	sourceType, hasType := source["type"].(string)
	if !hasType {
		if _, hasFileID := source["file_id"]; hasFileID {
			return k1DefaultImageTokens
		}
	}
	switch sourceType {
	case "text":
		var total int64
		if data, ok := asStringField(source, "data"); ok {
			total += countTokensK1(data)
		}
		if mediaType, ok := asStringField(source, "media_type"); ok {
			total += countTokensK1(mediaType)
		}
		return total
	case "base64":
		var total int64
		if data, ok := asStringField(source, "data"); ok {
			total += countTokensK1(data)
		}
		if mediaType, ok := asStringField(source, "media_type"); ok {
			total += countTokensK1(mediaType)
		}
		return total
	case "url":
		if url, ok := asStringField(source, "url"); ok {
			return countTokensK1(url)
		}
		return 0
	default:
		return countJSONValueTokensK1(source)
	}
}

func countImageBlockTokensK1(block map[string]any) int64 {
	sourceValue, exists := block["source"]
	if !exists {
		return countJSONValueTokensK1(block)
	}
	source, ok := sourceValue.(map[string]any)
	if !ok {
		return countJSONValueTokensK1(sourceValue)
	}
	sourceType, _ := source["type"].(string)
	switch sourceType {
	case "base64":
		if data, ok := asStringField(source, "data"); ok {
			return estimateImageTokensFromBase64OrDataURLK1(data)
		}
		return k1DefaultImageTokens
	case "url":
		url, ok := asStringField(source, "url")
		if !ok {
			return k1DefaultImageTokens
		}
		if _, data, isDataURL := parseDataURLK1(url); isDataURL {
			return estimateImageTokensFromBase64K1(data)
		}
		urlTokens := countTokensK1(url)
		if urlTokens > 64 {
			urlTokens = 64
		}
		return k1DefaultImageTokens + urlTokens
	case "file", "file_id":
		return k1DefaultImageTokens
	default:
		return countJSONValueTokensK1(source)
	}
}

func estimateImageTokensFromBase64OrDataURLK1(data string) int64 {
	if _, payload, isDataURL := parseDataURLK1(data); isDataURL {
		return estimateImageTokensFromBase64K1(payload)
	}
	return estimateImageTokensFromBase64K1(data)
}

func estimateImageTokensFromBase64K1(data string) int64 {
	normalized := stripBase64WhitespaceK1(data)
	decoded, err := base64.StdEncoding.Strict().DecodeString(normalized)
	if err != nil {
		return k1DefaultImageTokens
	}
	return estimateImageTokensFromBytesK1(decoded)
}

func estimateImageTokensFromBytesK1(data []byte) int64 {
	width, height, ok := imageDimensionsK1(data)
	if !ok {
		return k1DefaultImageTokens
	}
	pixels := uint64(width) * uint64(height)
	if pixels == 0 {
		return k1DefaultImageTokens
	}
	billedPixels := pixels
	if billedPixels > k1ImageMaxBilledPixels {
		billedPixels = k1ImageMaxBilledPixels
	}
	tokens := int64((billedPixels + k1ImagePixelsPerToken - 1) / k1ImagePixelsPerToken)
	if tokens < k1MinImageTokens {
		return k1MinImageTokens
	}
	if tokens > k1DefaultImageTokens {
		return k1DefaultImageTokens
	}
	return tokens
}

func parseDataURLK1(value string) (mediaType string, data string, ok bool) {
	dataPart, found := strings.CutPrefix(value, "data:")
	if !found {
		return "", "", false
	}
	metadata, payload, found := strings.Cut(dataPart, ",")
	if !found {
		return "", "", false
	}
	parts := strings.Split(metadata, ";")
	hasBase64 := false
	for _, part := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(part), "base64") {
			hasBase64 = true
			break
		}
	}
	if !hasBase64 {
		return "", "", false
	}
	if len(parts) == 0 {
		return "", "", false
	}
	mt := strings.TrimSpace(parts[0])
	if mt == "" {
		return "", "", false
	}
	return mt, payload, true
}

func stripBase64WhitespaceK1(data string) string {
	hasWhitespace := false
	for i := 0; i < len(data); i++ {
		b := data[i]
		if b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v' {
			hasWhitespace = true
			break
		}
	}
	if !hasWhitespace {
		return data
	}
	var sb strings.Builder
	sb.Grow(len(data))
	for _, c := range data {
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' {
			continue
		}
		_, _ = sb.WriteRune(c)
	}
	return sb.String()
}

func imageDimensionsK1(data []byte) (width, height uint32, ok bool) {
	if w, h, ok := pngDimensionsK1(data); ok {
		return w, h, true
	}
	if w, h, ok := jpegDimensionsK1(data); ok {
		return w, h, true
	}
	if w, h, ok := gifDimensionsK1(data); ok {
		return w, h, true
	}
	if w, h, ok := webpDimensionsK1(data); ok {
		return w, h, true
	}
	return 0, 0, false
}

var pngMagicK1 = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

func pngDimensionsK1(data []byte) (uint32, uint32, bool) {
	if len(data) < 24 || !strings.HasPrefix(string(data), string(pngMagicK1)) {
		return 0, 0, false
	}
	width := binary.BigEndian.Uint32(data[16:20])
	height := binary.BigEndian.Uint32(data[20:24])
	return width, height, true
}

var jpegSOFMarkersK1 = map[byte]bool{
	0xc0: true, 0xc1: true, 0xc2: true, 0xc3: true,
	0xc5: true, 0xc6: true, 0xc7: true,
	0xc9: true, 0xca: true, 0xcb: true,
	0xcd: true, 0xce: true, 0xcf: true,
}

func jpegDimensionsK1(data []byte) (uint32, uint32, bool) {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 0, 0, false
	}
	index := 2
	for index+9 < len(data) {
		for index < len(data) && data[index] != 0xff {
			index++
		}
		if index+3 >= len(data) {
			return 0, 0, false
		}
		for index < len(data) && data[index] == 0xff {
			index++
		}
		if index >= len(data) {
			return 0, 0, false
		}
		marker := data[index]
		index++
		if marker == 0xd8 || marker == 0xd9 || marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		if index+2 > len(data) {
			return 0, 0, false
		}
		segmentLen := int(binary.BigEndian.Uint16(data[index : index+2]))
		if segmentLen < 2 || index+segmentLen > len(data) {
			return 0, 0, false
		}
		if jpegSOFMarkersK1[marker] && segmentLen >= 7 {
			height := uint32(binary.BigEndian.Uint16(data[index+3 : index+5]))
			width := uint32(binary.BigEndian.Uint16(data[index+5 : index+7]))
			return width, height, true
		}
		index += segmentLen
	}
	return 0, 0, false
}

func gifDimensionsK1(data []byte) (uint32, uint32, bool) {
	if len(data) < 10 {
		return 0, 0, false
	}
	header := string(data[:6])
	if header != "GIF87a" && header != "GIF89a" {
		return 0, 0, false
	}
	width := uint32(binary.LittleEndian.Uint16(data[6:8]))
	height := uint32(binary.LittleEndian.Uint16(data[8:10]))
	return width, height, true
}

func webpDimensionsK1(data []byte) (uint32, uint32, bool) {
	if len(data) < 30 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	switch string(data[12:16]) {
	case "VP8X":
		if len(data) < 30 {
			return 0, 0, false
		}
		width := 1 + uint32(data[24]) + uint32(data[25])<<8 + uint32(data[26])<<16
		height := 1 + uint32(data[27]) + uint32(data[28])<<8 + uint32(data[29])<<16
		return width, height, true
	case "VP8L":
		if len(data) < 25 {
			return 0, 0, false
		}
		b0, b1, b2, b3 := uint32(data[21]), uint32(data[22]), uint32(data[23]), uint32(data[24])
		width := 1 + (((b1 & 0x3f) << 8) | b0)
		height := 1 + (((b3 & 0x0f) << 10) | (b2 << 2) | ((b1 & 0xc0) >> 6))
		return width, height, true
	case "VP8 ":
		if len(data) < 30 || data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, false
		}
		width := uint32(binary.LittleEndian.Uint16(data[26:28])) & 0x3fff
		height := uint32(binary.LittleEndian.Uint16(data[28:30])) & 0x3fff
		return width, height, true
	default:
		return 0, 0, false
	}
}

// serde_json preserves integer/float identity and uses decimal notation in [1e-5, 1e16).
func formatJSONNumberK1(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "null"
	}
	abs := math.Abs(v)
	if abs == 0 || abs >= 1e-5 && abs < 1e16 {
		s := strconv.FormatFloat(v, 'f', -1, 64)
		if !strings.ContainsRune(s, '.') {
			s += ".0"
		}
		return s
	}
	s := strconv.FormatFloat(v, 'e', -1, 64)
	parts := strings.SplitN(s, "e", 2)
	exponent, _ := strconv.Atoi(parts[1])
	return parts[0] + "e" + fmt.Sprintf("%+d", exponent)
}

func normalizeJSONNumberK1(v json.Number) string {
	s := string(v)
	if !strings.ContainsAny(s, ".eE") && s != "-0" {
		if strings.HasPrefix(s, "-") {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				return strconv.FormatInt(n, 10)
			}
		} else if n, err := strconv.ParseUint(s, 10, 64); err == nil {
			return strconv.FormatUint(n, 10)
		}
	}
	return formatJSONNumberK1(parseJSONFloatK1(s))
}

var k1PowersOfTen = func() [309]float64 {
	var powers [309]float64
	for i := range powers {
		powers[i], _ = strconv.ParseFloat("1e"+strconv.Itoa(i), 64)
	}
	return powers
}()

// k1's serde_json build omits float_roundtrip and accumulates a u64 significand.
func parseJSONFloatK1(s string) float64 {
	negative := strings.HasPrefix(s, "-")
	if negative {
		s = s[1:]
	}
	mantissa, exponentText, hasExponent := strings.Cut(strings.ToLower(s), "e")
	var significand uint64
	exponent, fractional := 0, false
	overflow := false
	for _, digit := range mantissa {
		if digit == '.' {
			fractional = true
			continue
		}
		n := uint64(digit - '0')
		if overflow || significand > (math.MaxUint64-n)/10 {
			overflow = true
			if !fractional {
				exponent++
			}
			continue
		}
		significand = significand*10 + n
		if fractional {
			exponent--
		}
	}
	if hasExponent {
		n, err := strconv.ParseInt(exponentText, 10, 32)
		if err != nil {
			if significand == 0 || strings.HasPrefix(exponentText, "-") {
				if negative {
					return math.Copysign(0, -1)
				}
				return 0
			}
			return math.Inf(1)
		}
		exponent += int(n)
	}
	f := float64(significand)
	for exponent < -308 && f != 0 {
		f /= 1e308
		exponent += 308
	}
	if exponent >= 0 {
		if exponent > 308 {
			f = math.Inf(1)
		} else {
			f *= k1PowersOfTen[exponent]
		}
	} else {
		f /= k1PowersOfTen[-exponent]
	}
	if negative {
		return -f
	}
	return f
}

func countJSONValueTokensK1(value any) int64 {
	switch v := value.(type) {
	case nil:
		return countTokensK1("null")
	case bool:
		if v {
			return countTokensK1("true")
		}
		return countTokensK1("false")
	case float64:
		return countTokensK1(formatJSONNumberK1(v))
	case json.Number:
		return countTokensK1(normalizeJSONNumberK1(v))
	case string:
		return countTokensK1(v)
	case []any:
		var total int64
		for _, item := range v {
			total += countJSONValueTokensK1(item)
		}
		return total
	case map[string]any:
		serialized, err := marshalK1(v)
		if err != nil {
			return 0
		}
		return countTokensK1(string(serialized))
	default:
		serialized, err := marshalK1(v)
		if err != nil {
			return 0
		}
		return countTokensK1(string(serialized))
	}
}

// Standard Go JSON escapes U+2028/U+2029 and formats floats differently from serde_json.
func marshalK1(v any) ([]byte, error) {
	var out strings.Builder
	if err := appendJSONK1(&out, v); err != nil {
		return nil, err
	}
	return []byte(out.String()), nil
}

func appendJSONK1(out *strings.Builder, value any) error {
	switch v := value.(type) {
	case nil:
		_, _ = out.WriteString("null")
	case bool:
		_, _ = out.WriteString(strconv.FormatBool(v))
	case float64:
		_, _ = out.WriteString(formatJSONNumberK1(v))
	case json.Number:
		_, _ = out.WriteString(normalizeJSONNumberK1(v))
	case string:
		var encoded strings.Builder
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(v); err != nil {
			return err
		}
		text := strings.TrimSuffix(encoded.String(), "\n")
		// Decode only real escapes; a literal backslash-u sequence must stay literal.
		for i := 0; i < len(text); i++ {
			if text[i] == '\\' && i+1 < len(text) {
				if i+6 <= len(text) && (text[i:i+6] == `\u2028` || text[i:i+6] == `\u2029`) {
					if text[i+5] == '8' {
						_, _ = out.WriteRune('\u2028')
					} else {
						_, _ = out.WriteRune('\u2029')
					}
					i += 5
					continue
				}
				_, _ = out.WriteString(text[i : i+2])
				i++
				continue
			}
			_ = out.WriteByte(text[i])
		}
	case []any:
		_ = out.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				_ = out.WriteByte(',')
			}
			if err := appendJSONK1(out, item); err != nil {
				return err
			}
		}
		_ = out.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		_ = out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				_ = out.WriteByte(',')
			}
			if err := appendJSONK1(out, key); err != nil {
				return err
			}
			_ = out.WriteByte(':')
			if err := appendJSONK1(out, v[key]); err != nil {
				return err
			}
		}
		_ = out.WriteByte('}')
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		var normalized any
		decoder := json.NewDecoder(strings.NewReader(string(encoded)))
		decoder.UseNumber()
		if err := decoder.Decode(&normalized); err != nil {
			return err
		}
		return appendJSONK1(out, normalized)
	}
	return nil
}
