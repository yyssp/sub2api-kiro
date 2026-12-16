// Package qwenguardtokenizer implements the pinned Qwen3Guard tokenizer locally.
// No request text, tokenization request, or model call leaves this process.
package qwenguardtokenizer

import (
	"container/heap"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
	"golang.org/x/text/unicode/norm"
)

//go:embed tokenizer.json
var modelJSON []byte

//go:embed template.json
var templateJSON []byte

const Revision = "qwen3guard-6ec42827da0c1ff11e7a49dc269d2e810d27e108-tokenizer-v1"
const MaxPromptTokens = 6000
const MaxChunks = 32
const OverlapTokens = 128

var ErrChunkLimit = errors.New("inspection_chunk_limit")
var once sync.Once
var model *tokenizer
var loadError error

type pair struct{ left, right string }
type tokenizer struct {
	ranks          map[pair]int
	vocab          map[string]int
	specials       map[string]int
	specialOrder   []string
	pattern        string
	prefix, suffix string
}

func load() (*tokenizer, error) {
	once.Do(func() {
		var data struct {
			Model struct {
				Vocab  map[string]int `json:"vocab"`
				Merges [][2]string    `json:"merges"`
			} `json:"model"`
			Added []struct {
				Content string `json:"content"`
				ID      int    `json:"id"`
			} `json:"added_tokens"`
			Pre struct {
				Parts []struct {
					Pattern struct {
						Regex string `json:"Regex"`
					} `json:"pattern"`
				} `json:"pretokenizers"`
			} `json:"pre_tokenizer"`
		}
		if loadError = json.Unmarshal(modelJSON, &data); loadError != nil {
			return
		}
		var tmpl struct {
			Prefix string `json:"prefix"`
			Suffix string `json:"suffix"`
		}
		if loadError = json.Unmarshal(templateJSON, &tmpl); loadError != nil {
			return
		}
		decoder := map[rune]byte{}
		var alphabet []int
		for i := 33; i <= 126; i++ {
			alphabet = append(alphabet, i)
		}
		for i := 161; i <= 172; i++ {
			alphabet = append(alphabet, i)
		}
		for i := 174; i <= 255; i++ {
			alphabet = append(alphabet, i)
		}
		present := map[int]bool{}
		for _, b := range alphabet {
			present[b] = true
			decoder[rune(b)] = byte(b)
		}
		n := 0
		for b := 0; b < 256; b++ {
			if !present[b] {
				decoder[rune(256+n)] = byte(b)
				n++
			}
		}
		decode := func(s string) string {
			b := []byte{}
			for _, r := range s {
				b = append(b, decoder[r])
			}
			return string(b)
		}
		model = &tokenizer{ranks: map[pair]int{}, vocab: map[string]int{}, specials: map[string]int{}, pattern: data.Pre.Parts[0].Pattern.Regex, prefix: tmpl.Prefix, suffix: tmpl.Suffix}
		for text, id := range data.Model.Vocab {
			model.vocab[decode(text)] = id
		}
		for rank, p := range data.Model.Merges {
			model.ranks[pair{decode(p[0]), decode(p[1])}] = rank
		}
		for _, p := range data.Added {
			model.specials[p.Content] = p.ID
			model.specialOrder = append(model.specialOrder, p.Content)
		}
		sort.Slice(model.specialOrder, func(i, j int) bool { return len(model.specialOrder[i]) > len(model.specialOrder[j]) })
	})
	return model, loadError
}

type node struct {
	text                string
	next, prev, version int
	alive               bool
}
type edge struct{ rank, left, right, lv, rv int }
type edges []edge

func (h edges) Len() int { return len(h) }
func (h edges) Less(i, j int) bool {
	if h[i].rank == h[j].rank {
		return h[i].left < h[j].left
	}
	return h[i].rank < h[j].rank
}
func (h edges) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *edges) Push(x any) {
	value, ok := x.(edge)
	if !ok {
		panic("qwen guard tokenizer: invalid heap item")
	}
	*h = append(*h, value)
}
func (h *edges) Pop() any { a := *h; x := a[len(a)-1]; *h = a[:len(a)-1]; return x }

func (t *tokenizer) bpe(ctx context.Context, text string) ([]int, error) {
	if id, ok := t.vocab[text]; ok {
		return []int{id}, nil
	}
	if text == "" {
		return nil, nil
	}
	nodes := make([]node, len(text))
	q := &edges{}
	for i := range nodes {
		nodes[i] = node{text: string([]byte{text[i]}), prev: i - 1, next: i + 1, alive: true}
	}
	nodes[len(nodes)-1].next = -1
	add := func(left int) {
		if left < 0 {
			return
		}
		right := nodes[left].next
		if right < 0 {
			return
		}
		if rank, ok := t.ranks[pair{nodes[left].text, nodes[right].text}]; ok {
			heap.Push(q, edge{rank, left, right, nodes[left].version, nodes[right].version})
		}
	}
	for i := range nodes {
		add(i)
	}
	iterations := 0
	for q.Len() > 0 {
		iterations++
		if iterations%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		e, ok := heap.Pop(q).(edge)
		if !ok {
			return nil, errors.New("qwen guard tokenizer: invalid heap item")
		}
		l, r := &nodes[e.left], &nodes[e.right]
		if !l.alive || !r.alive || l.next != e.right || l.version != e.lv || r.version != e.rv {
			continue
		}
		l.text += r.text
		l.next = r.next
		l.version++
		r.alive = false
		r.version++
		if l.next >= 0 {
			nodes[l.next].prev = e.left
		}
		add(l.prev)
		add(e.left)
	}
	ids := []int{}
	for i := 0; i >= 0; i = nodes[i].next {
		id, ok := t.vocab[nodes[i].text]
		if !ok {
			return nil, errors.New("tokenizer_vocabulary_error")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (t *tokenizer) ordinary(ctx context.Context, text string) ([]int, error) {
	text = norm.NFC.String(text)
	expression, err := regexp2.Compile(t.pattern, regexp2.None)
	if err != nil {
		return nil, err
	}
	expression.MatchTimeout = 100 * time.Millisecond
	ids := []int{}
	m, err := expression.FindStringMatch(text)
	for m != nil && err == nil {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		part, e := t.bpe(ctx, m.String())
		if e != nil {
			return nil, e
		}
		ids = append(ids, part...)
		m, err = expression.FindNextMatch(m)
	}
	return ids, err
}

func Encode(ctx context.Context, text string) ([]int, error) {
	t, err := load()
	if err != nil {
		return nil, err
	}
	ids := []int{}
	for len(text) > 0 {
		first := len(text)
		special := ""
		for _, token := range t.specialOrder {
			if at := strings.Index(text, token); at >= 0 && at < first {
				first = at
				special = token
			}
		}
		part, err := t.ordinary(ctx, text[:first])
		if err != nil {
			return nil, err
		}
		ids = append(ids, part...)
		if special == "" {
			break
		}
		ids = append(ids, t.specials[special])
		text = text[first+len(special):]
	}
	return ids, nil
}

func PromptTokens(ctx context.Context, text string) (int, error) {
	t, err := load()
	if err != nil {
		return 0, err
	}
	ids, err := Encode(ctx, t.prefix+text+t.suffix)
	return len(ids), err
}

// Split preserves every original byte. Every chunk is recounted with the exact
// model template; overlap is bounded by tokens and never splits a UTF-8 rune.
func Split(ctx context.Context, text string, maxTokens, maxChunks, overlap int) ([]string, error) {
	if !utf8.ValidString(text) || maxTokens < 512 || maxTokens > MaxPromptTokens || maxChunks < 1 || overlap < 0 || overlap > 256 {
		return nil, errors.New("invalid_token_chunk_config")
	}
	if text == "" {
		return []string{""}, nil
	}
	runes := []rune(text)
	chunks := []string{}
	for start := 0; start < len(runes); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(chunks) >= maxChunks {
			return nil, ErrChunkLimit
		}
		end := min(start+12000, len(runes))
		n, err := PromptTokens(ctx, string(runes[start:end]))
		if err != nil {
			return nil, err
		}
		if n > maxTokens {
			low, high := start+1, end
			for low < high {
				mid := (low + high + 1) / 2
				n, err = PromptTokens(ctx, string(runes[start:mid]))
				if err != nil {
					return nil, err
				}
				if n <= maxTokens {
					low = mid
				} else {
					high = mid - 1
				}
			}
			end = low
		}
		chunk := string(runes[start:end])
		n, err = PromptTokens(ctx, chunk)
		if err != nil {
			return nil, err
		}
		if n > maxTokens {
			return nil, errors.New("tokenizer_chunk_overflow")
		}
		chunks = append(chunks, chunk)
		if end == len(runes) {
			break
		}
		back := min(overlap, end-start-1)
		for back > 0 {
			ids, e := Encode(ctx, string(runes[end-back:end]))
			if e != nil {
				return nil, e
			}
			if len(ids) <= overlap {
				break
			}
			back--
		}
		start = end - back
	}
	return chunks, nil
}
