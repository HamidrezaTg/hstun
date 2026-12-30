package web

import (
	"encoding/json"
	"io"
)

func jsonEnc(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	return e.Encode(v)
}
