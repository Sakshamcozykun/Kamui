package anime

import (
	"encoding/json"
	"math"
)

// decodeDevalue decodes a SvelteKit devalue payload: a flat array in which
// every value is referenced by index. TypeScript-style wrappers such as
// ["Date", "iso"] keep their payload.
func decodeDevalue(data []any) any {
	return decodeDevalueChunks(data, nil)
}

// decodeDevalueChunks is decodeDevalue with SvelteKit's streamed chunks.
// A ["Promise", index] wrapper points at a flat slot holding a chunk id;
// when chunks has that id, the chunk's decoded value is substituted.
func decodeDevalueChunks(data []any, chunks map[int]any) any {
	memo := make(map[int]any)

	var walk func(i int) any
	walk = func(i int) any {
		if i < 0 {
			// -1 is undefined, the other negatives are holes or non-JSON
			// special numbers (NaN, infinities, -0). Treat them all as nil.
			return nil
		}
		if v, ok := memo[i]; ok {
			return v
		}
		if i >= len(data) {
			return nil
		}

		switch v := data[i].(type) {
		case []any:
			if len(v) > 0 {
				if tag, ok := v[0].(string); ok {
					if (tag == "Promise" || tag == "Chunk") && len(v) > 1 {
						var out any
						if idx, ok := devalueIndex(v[1]); ok {
							out = walk(idx)
						}
						if id, ok := devalueIndex(out); ok {
							if c, found := chunks[id]; found {
								out = c
							}
						}
						memo[i] = out
						return out
					}
					var out any
					if len(v) > 1 {
						out = v[1]
					}
					memo[i] = out
					return out
				}
			}
			out := make([]any, len(v))
			memo[i] = out
			for j, ref := range v {
				if idx, ok := devalueIndex(ref); ok {
					out[j] = walk(idx)
				}
			}
			return out
		case map[string]any:
			out := make(map[string]any, len(v))
			memo[i] = out
			for k, ref := range v {
				if idx, ok := devalueIndex(ref); ok {
					out[k] = walk(idx)
				} else {
					out[k] = nil
				}
			}
			return out
		default:
			memo[i] = data[i]
			return data[i]
		}
	}

	return walk(0)
}

func devalueIndex(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) {
			return 0, false
		}
		if n < math.MinInt32 || n > math.MaxInt32 {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	default:
		return 0, false
	}
}
