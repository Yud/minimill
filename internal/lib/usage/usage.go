package usage

import "encoding/json"

// Add adds two usage reports, as runtimes report them.
// Numbers in both are summed; any other field takes b's value. Runtimes
// name their own fields, so none are assumed. A report that isn't a JSON
// object is kept only when the other is empty.
func Add(a, b json.RawMessage) json.RawMessage {
	if len(a) == 0 || string(a) == "null" {
		return b
	}
	if len(b) == 0 || string(b) == "null" {
		return a
	}
	var ma, mb map[string]any
	if json.Unmarshal(a, &ma) != nil || json.Unmarshal(b, &mb) != nil {
		return b
	}
	for k, v := range mb {
		x, xok := ma[k].(float64)
		y, yok := v.(float64)
		if xok && yok {
			ma[k] = x + y
		} else {
			ma[k] = v
		}
	}
	out, err := json.Marshal(ma)
	if err != nil {
		return b
	}
	return out
}
