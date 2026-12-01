package xrun

import "encoding/base64"

func base64Std(s string) string    { return base64.StdEncoding.EncodeToString([]byte(s)) }
func base64URLRaw(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
